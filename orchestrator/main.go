package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	wflog "warframe-log"
)

type Config struct {
	ArchonHuntEnabled   bool   `json:"archon_hunt_enabled"`
	HotfixEnabled       bool   `json:"hotfix_enabled"`
	InvasionEnabled     bool   `json:"invasion_enabled"`
	FissuresEnabled     bool   `json:"fissures_enabled"`
	ArbitrationEnabled  bool   `json:"arbitration_enabled"`
	VoidTraderEnabled   bool   `json:"voidtrader_enabled"`
	SortieEnabled       bool   `json:"sortie_enabled"`
	ResetEnabled        bool   `json:"reset_enabled"`
	WeeklyEnabled       bool   `json:"weekly_enabled"`
	WatchdogEnabled     bool   `json:"watchdog_enabled"`
	ArchonHuntSchedule  string `json:"archon_hunt_schedule"` // "weekly" or "daily" for testing
	HotfixInterval      int    `json:"hotfix_interval"`      // hours
	InvasionInterval    int    `json:"invasion_interval"`    // minutes
	FissuresInterval    int    `json:"fissures_interval"`    // seconds
	ArbitrationInterval int    `json:"arbitration_interval"` // seconds
	VoidTraderInterval  int    `json:"voidtrader_interval"`  // seconds
	SortieInterval      int    `json:"sortie_interval"`      // seconds
	ResetInterval       int    `json:"reset_interval"`       // seconds
	WeeklyInterval      int    `json:"weekly_interval"`      // seconds
	WatchdogInterval    int    `json:"watchdog_interval"`    // seconds
	// LogRetentionDays borne le journal structure sur disque. Un journal qui
	// remplit le disque finit par tuer le service qu'il devait diagnostiquer.
	LogRetentionDays int `json:"log_retention_days"`
	// LogMaxTotalMB plafonne en plus la taille du dossier logs/, tous bots
	// confondus : l'age seul ne borne rien si un bot s'emballe. Part du budget
	// de 125 Mo du bot sur le VPS (60 Mo de journal systemd + 50 Mo ici).
	LogMaxTotalMB int    `json:"log_max_total_mb"`
	BinaryPath    string `json:"binary_path"` // path to bot binaries
	LogLevel      string `json:"log_level"`   // "info", "debug", "error"
}

// botSpec describes one managed bot. Adding a bot means adding one line to
// botSpecs, nothing else.
type botSpec struct {
	Key     string // process key, also used in status output
	Dir     string // subdirectory and binary base name
	Label   string // log prefix
	Emoji   string
	Status  string // short name for the status line
	Enabled func(*Config) bool
}

var botSpecs = []botSpec{
	{"archon-hunt", "archon-hunt-bot", "[ARCHON]", "🏹", "Archon", func(c *Config) bool { return c.ArchonHuntEnabled }},
	{"hotfix", "hotfix-bot", "[HOTFIX]", "🔥", "Hotfix", func(c *Config) bool { return c.HotfixEnabled }},
	{"invasion", "invasion-bot", "[INVASION]", "⚔️", "Invasion", func(c *Config) bool { return c.InvasionEnabled }},
	{"fissures", "fissures-bot", "[FISSURES]", "🌀", "Fissures", func(c *Config) bool { return c.FissuresEnabled }},
	{"arbitration", "arbitration-bot", "[ARBITRATION]", "🎲", "Arbitrage", func(c *Config) bool { return c.ArbitrationEnabled }},
	{"voidtrader", "voidtrader-bot", "[VOIDTRADER]", "🛒", "Baro", func(c *Config) bool { return c.VoidTraderEnabled }},
	{"sortie", "sortie-bot", "[SORTIE]", "🎯", "Sortie", func(c *Config) bool { return c.SortieEnabled }},
	{"reset", "reset-bot", "[RESET]", "🗓️", "Reset", func(c *Config) bool { return c.ResetEnabled }},
	{"weekly", "weekly-bot", "[WEEKLY]", "📅", "Hebdo", func(c *Config) bool { return c.WeeklyEnabled }},
	{"watchdog", "watchdog-bot", "[WATCHDOG]", "🩺", "Watchdog", func(c *Config) bool { return c.WatchdogEnabled }},
}

// BotProcess tracks one child. Running is the supervisor's own view of
// liveness: reading exec.Cmd.ProcessState from here would race with the
// cmd.Run() goroutine, which writes it inside Wait() without our lock.
// All fields are guarded by Orchestrator.mu.
type BotProcess struct {
	Name    string
	Cmd     *exec.Cmd
	Cancel  context.CancelFunc
	Enabled bool
	Running bool
}

// Crash-loop backoff. The monitor ticks every 30s, so a delay shorter than
// that is effectively one tick.
const (
	healthyUptime    = 60 * time.Second // survived this long => not crash-looping
	restartBaseDelay = 15 * time.Second
	restartMaxDelay  = 5 * time.Minute
	maxBackoffShift  = 8 // keeps the doubling from overflowing
)

// restartState throttles a bot that keeps dying on startup, e.g. one missing
// its webhook. Guarded by Orchestrator.mu.
type restartState struct {
	failures  int
	nextRetry time.Time
}

func restartDelay(failures int) time.Duration {
	if failures <= 0 {
		return 0
	}
	if failures > maxBackoffShift {
		return restartMaxDelay
	}

	delay := restartBaseDelay << (failures - 1)
	if delay > restartMaxDelay {
		return restartMaxDelay
	}
	return delay
}

type Orchestrator struct {
	config    *Config
	processes map[string]*BotProcess
	restarts  map[string]*restartState
	mu        sync.RWMutex
}

func main() {
	// Journal structure sur disque, en plus du flux systemd. Installe en
	// premier: tout ce qui suit doit y etre capture.
	defer wflog.Init("orchestrator", wflog.Dir(), wflog.Retention()).Close()

	config, err := loadConfiguration()
	if err != nil {
		log.Fatalf("Failed to load configuration: %v", err)
	}
	// Le journal a ete installe avant la lecture de la configuration : il
	// prend maintenant les memes bornes que celles transmises aux bots, sinon
	// deux budgets differents purgeraient le meme dossier.
	wflog.SetLimits(time.Duration(config.LogRetentionDays)*24*time.Hour, int64(config.LogMaxTotalMB)<<20)

	orchestrator := &Orchestrator{
		config:    config,
		processes: make(map[string]*BotProcess),
		restarts:  make(map[string]*restartState),
	}
	for _, spec := range botSpecs {
		orchestrator.restarts[spec.Key] = &restartState{}
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Handle shutdown signals
	sigChan := make(chan os.Signal, 1)
	signal.Notify(sigChan, syscall.SIGINT, syscall.SIGTERM)

	go func() {
		<-sigChan
		log.Println("🛑 Shutdown signal received, stopping all bots...")
		orchestrator.stopAllBots()
		cancel()
	}()

	log.Println("🎯 Starting Warframe Bot Orchestrator...")
	log.Printf("📄 Configuration partagee: %s", orchestrator.sharedConfigPath())
	orchestrator.displayStatus()

	// Start enabled bots
	orchestrator.startBots(ctx)

	// Publie l etat des le demarrage: sans ca le watchdog voit un fichier
	// absent et le rapporte comme une panne pendant la premiere minute.
	orchestrator.publishStatus()

	// Monitor and restart failed bots
	orchestrator.monitor(ctx)

	log.Println("🛑 Orchestrator stopped")
}

func loadConfiguration() (*Config, error) {
	loadEnvFile()

	// Default configuration
	config := &Config{
		ArchonHuntEnabled:   true,
		HotfixEnabled:       true,
		InvasionEnabled:     true,
		FissuresEnabled:     true,
		ArbitrationEnabled:  true,
		VoidTraderEnabled:   true,
		SortieEnabled:       true,
		ResetEnabled:        true,
		WeeklyEnabled:       false, // opt-in: sans WEEKLY_WEBHOOK_URL le bot refuse de demarrer
		WatchdogEnabled:     true,
		ArchonHuntSchedule:  "weekly",
		HotfixInterval:      4,    // 4 hours (0h15, 4h15, 8h15, etc)
		InvasionInterval:    10,   // 10 minutes
		FissuresInterval:    60,   // 60 seconds
		ArbitrationInterval: 60,   // 60 seconds, arbitrations rotate hourly
		VoidTraderInterval:  1800, // 30 min, Baro moves every two weeks
		SortieInterval:      3600, // hourly, the sortie rotates once a day
		ResetInterval:       900,  // 15 min, the weekly reset lands Monday 00:00 UTC
		WeeklyInterval:      900,  // 15 min, une seule annonce par module et par semaine
		WatchdogInterval:    120,  // 2 min: fast enough to catch an outage, slow enough to stay quiet
		LogRetentionDays:    60,
		LogMaxTotalMB:       wflog.DefaultMaxTotalMB,
		BinaryPath:          ".",
		LogLevel:            "info",
	}

	// Override from environment variables
	if enabled := os.Getenv("ARCHON_HUNT_ENABLED"); enabled != "" {
		config.ArchonHuntEnabled = strings.ToLower(enabled) == "true"
	}
	if enabled := os.Getenv("HOTFIX_ENABLED"); enabled != "" {
		config.HotfixEnabled = strings.ToLower(enabled) == "true"
	}
	if enabled := os.Getenv("INVASION_ENABLED"); enabled != "" {
		config.InvasionEnabled = strings.ToLower(enabled) == "true"
	}
	if enabled := os.Getenv("FISSURES_ENABLED"); enabled != "" {
		config.FissuresEnabled = strings.ToLower(enabled) == "true"
	}
	if enabled := os.Getenv("ARBITRATION_ENABLED"); enabled != "" {
		config.ArbitrationEnabled = strings.ToLower(enabled) == "true"
	}
	if enabled := os.Getenv("VOIDTRADER_ENABLED"); enabled != "" {
		config.VoidTraderEnabled = strings.ToLower(enabled) == "true"
	}
	if enabled := os.Getenv("SORTIE_ENABLED"); enabled != "" {
		config.SortieEnabled = strings.ToLower(enabled) == "true"
	}
	if enabled := os.Getenv("RESET_ENABLED"); enabled != "" {
		config.ResetEnabled = strings.ToLower(enabled) == "true"
	}
	if enabled := os.Getenv("WEEKLY_ENABLED"); enabled != "" {
		config.WeeklyEnabled = strings.ToLower(enabled) == "true"
	}
	if enabled := os.Getenv("WATCHDOG_ENABLED"); enabled != "" {
		config.WatchdogEnabled = strings.ToLower(enabled) == "true"
	}

	if interval := os.Getenv("HOTFIX_POLL_INTERVAL_HOURS"); interval != "" {
		if i, err := strconv.Atoi(interval); err == nil && i > 0 {
			config.HotfixInterval = i
		}
	}
	if interval := os.Getenv("INVASION_POLL_INTERVAL_MINUTES"); interval != "" {
		if i, err := strconv.Atoi(interval); err == nil && i > 0 {
			config.InvasionInterval = i
		}
	}
	if interval := os.Getenv("FISSURES_POLL_INTERVAL_SECONDS"); interval != "" {
		if i, err := strconv.Atoi(interval); err == nil && i > 0 {
			config.FissuresInterval = i
		}
	}
	if interval := os.Getenv("ARBITRATION_POLL_INTERVAL_SECONDS"); interval != "" {
		if i, err := strconv.Atoi(interval); err == nil && i > 0 {
			config.ArbitrationInterval = i
		}
	}

	// Load JSON config override
	if file, err := os.Open("orchestrator-config.json"); err == nil {
		defer file.Close()
		if err := json.NewDecoder(file).Decode(config); err != nil {
			log.Printf("Warning: Failed to parse orchestrator-config.json: %v", err)
		}
	}

	// exec resolves a relative command path against cmd.Dir, so a relative
	// binary_path would make every bot be looked up inside its own directory
	// twice over ("archon-hunt-bot/archon-hunt-bot/archon-hunt-bot"). Pin it.
	if abs, err := filepath.Abs(config.BinaryPath); err == nil {
		config.BinaryPath = abs
	} else {
		log.Printf("Warning: could not resolve binary_path %q: %v", config.BinaryPath, err)
	}

	return config, nil
}

// sharedConfigPath is the single config.json every bot reads.
func (o *Orchestrator) sharedConfigPath() string {
	path := filepath.Join(o.config.BinaryPath, "config.json")
	if abs, err := filepath.Abs(path); err == nil {
		return abs
	}
	return path
}

// childEnv is the environment handed to every bot. It already carries the root
// .env (loadEnvFile ran at startup and the bots inherit it), plus the path of
// the shared config.json so no bot needs its own copy.
func (o *Orchestrator) childEnv() []string {
	env := append(os.Environ(), "WF_CONFIG_PATH="+o.sharedConfigPath())
	env = append(env, fmt.Sprintf("HOTFIX_POLL_INTERVAL_HOURS=%d", o.config.HotfixInterval))
	env = append(env, fmt.Sprintf("INVASION_POLL_INTERVAL_MINUTES=%d", o.config.InvasionInterval))
	env = append(env, fmt.Sprintf("FISSURES_POLL_INTERVAL_SECONDS=%d", o.config.FissuresInterval))
	env = append(env, fmt.Sprintf("ARBITRATION_POLL_INTERVAL_SECONDS=%d", o.config.ArbitrationInterval))
	env = append(env, fmt.Sprintf("VOIDTRADER_POLL_INTERVAL_SECONDS=%d", o.config.VoidTraderInterval))
	env = append(env, fmt.Sprintf("SORTIE_POLL_INTERVAL_SECONDS=%d", o.config.SortieInterval))
	env = append(env, fmt.Sprintf("RESET_POLL_INTERVAL_SECONDS=%d", o.config.ResetInterval))
	env = append(env, fmt.Sprintf("WEEKLY_POLL_INTERVAL_SECONDS=%d", o.config.WeeklyInterval))
	env = append(env, fmt.Sprintf("WATCHDOG_POLL_INTERVAL_SECONDS=%d", o.config.WatchdogInterval))
	// Le watchdog lit l'etat publie par l'orchestrateur pour savoir quels bots
	// tournent. Meme motif que WF_CONFIG_PATH: un chemin absolu transmis, pas
	// une convention relative que chaque bot devrait redeviner.
	env = append(env, "WF_STATUS_PATH="+o.statusPath())
	// Journal structure et etats de sante: un seul dossier partage par tous les
	// bots, transmis en absolu comme WF_CONFIG_PATH. Sans chemin explicite,
	// chaque bot ecrirait dans son propre sous-dossier et le watchdog n'aurait
	// rien de central a relire.
	env = append(env, "WF_LOG_DIR="+o.logDir())
	env = append(env, fmt.Sprintf("WF_LOG_RETENTION_DAYS=%d", o.config.LogRetentionDays))
	env = append(env, fmt.Sprintf("WF_LOG_MAX_TOTAL_MB=%d", o.config.LogMaxTotalMB))
	return env
}

func (o *Orchestrator) startBots(ctx context.Context) {
	for _, spec := range botSpecs {
		if spec.Enabled(o.config) {
			o.startBot(ctx, spec)
		}
	}
}

func (o *Orchestrator) startBot(ctx context.Context, spec botSpec) {
	botCtx, cancel := context.WithCancel(ctx)

	binaryName := spec.Dir
	if runtime.GOOS == "windows" {
		binaryName += ".exe"
	}

	botDir := filepath.Join(o.config.BinaryPath, spec.Dir)
	cmd := exec.CommandContext(botCtx, filepath.Join(botDir, binaryName))
	cmd.Dir = botDir
	cmd.Env = o.childEnv()
	cmd.Stdout = &logWriter{prefix: spec.Label}
	cmd.Stderr = &logWriter{prefix: spec.Label}

	process := &BotProcess{
		Name:    spec.Key,
		Cmd:     cmd,
		Cancel:  cancel,
		Enabled: true,
		Running: true,
	}

	o.mu.Lock()
	o.processes[spec.Key] = process
	o.mu.Unlock()

	go func() {
		log.Printf("%s Starting %s bot...", spec.Emoji, spec.Status)
		started := time.Now()
		err := cmd.Run()
		uptime := time.Since(started)

		o.mu.Lock()
		process.Running = false
		state := o.restarts[spec.Key]
		if uptime >= healthyUptime {
			state.failures = 0
		} else {
			state.failures++
		}
		failures := state.failures // copied under the lock, logged after
		delay := restartDelay(failures)
		state.nextRetry = time.Now().Add(delay)
		o.mu.Unlock()

		if ctx.Err() != nil {
			return // shutting down, not a crash
		}

		// Republie hors du verrou (publishStatus prend RLock). Sans ca l etat
		// resterait a running:true jusqu au prochain tick de 30 s, et le
		// watchdog annoncerait un bot vivant alors qu il vient de mourir.
		o.publishStatus()

		if err != nil {
			log.Printf("❌ %s bot failed after %s: %v", spec.Status, uptime.Truncate(time.Second), err)
		}
		if delay > 0 {
			log.Printf("⏳ %s redemarrera dans %s (echec n°%d)", spec.Status, delay, failures)
		}
	}()
}

func (o *Orchestrator) monitor(ctx context.Context) {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()

	displayTicker := time.NewTicker(10 * time.Second)
	defer displayTicker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			o.checkProcesses(ctx)
			o.publishStatus()
		case <-displayTicker.C:
			o.displayStatus()
		}
	}
}

func (o *Orchestrator) checkProcesses(ctx context.Context) {
	for _, spec := range botSpecs {
		if !spec.Enabled(o.config) {
			continue
		}

		o.mu.RLock()
		process, exists := o.processes[spec.Key]
		state := o.restarts[spec.Key]
		dead := exists && process.Enabled && !process.Running
		throttled := dead && time.Now().Before(state.nextRetry)
		o.mu.RUnlock()

		if dead && !throttled {
			log.Printf("🔄 Restarting %s bot...", spec.Key)
			o.startBot(ctx, spec)
		}
	}
}

func (o *Orchestrator) stopAllBots() {
	o.mu.Lock()
	defer o.mu.Unlock()

	for name, process := range o.processes {
		log.Printf("🛑 Stopping %s bot...", name)
		if process.Cancel != nil {
			process.Cancel()
		}
		if process.Cmd != nil && process.Cmd.Process != nil {
			process.Cmd.Process.Kill()
		}
	}
}

func (o *Orchestrator) displayStatus() {
	parts := make([]string, 0, len(botSpecs))
	for _, spec := range botSpecs {
		parts = append(parts, fmt.Sprintf("%s: %s", spec.Status, o.getBotStatus(spec.Key)))
	}

	fmt.Printf("\r🎯 ORCHESTRATOR STATUS | %s | Time: %s",
		strings.Join(parts, " | "), time.Now().Format("15:04:05"))
}

func (o *Orchestrator) getBotStatus(name string) string {
	o.mu.RLock()
	defer o.mu.RUnlock()

	if process, exists := o.processes[name]; exists {
		if process.Running {
			return "🟢"
		} else if process.Enabled {
			return "🟡"
		}
	}
	return "🔴"
}

// logWriter relaie la sortie d'un bot vers systemd, **sans passer par le
// journal structure**.
//
// Un log.Printf ici irait dans orchestrator-YYYY-MM-DD.jsonl, alors que le bot
// vient deja d'ecrire la meme ligne dans le sien. Mesure du 2026-08-21 :
// « Checking fissures... » apparaissait 444 fois cote fissures et 444 fois cote
// orchestrateur. Volume double, et tout grep remontait chaque ligne en double.
//
// Chaque bot journalise ce qui le concerne ; le fichier de l'orchestrateur ne
// garde que ce que l'orchestrateur fait lui-meme — demarrages, morts,
// redemarrages.
type logWriter struct {
	prefix string
}

func (lw *logWriter) Write(p []byte) (n int, err error) {
	lines := strings.Split(strings.TrimSpace(string(p)), "\n")
	for _, line := range lines {
		if line != "" {
			fmt.Fprintf(os.Stderr, "%s %s\n", lw.prefix, line)
		}
	}
	return len(p), nil
}

func loadEnvFile() {
	file, err := os.Open(".env")
	if err != nil {
		return
	}
	defer file.Close()

	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}

		parts := strings.SplitN(line, "=", 2)
		if len(parts) == 2 {
			key := strings.TrimSpace(parts[0])
			value := strings.TrimSpace(parts[1])
			if len(value) >= 2 && ((value[0] == '"' && value[len(value)-1] == '"') || (value[0] == '\'' && value[len(value)-1] == '\'')) {
				value = value[1 : len(value)-1]
			}
			os.Setenv(key, value)
		}
	}
}

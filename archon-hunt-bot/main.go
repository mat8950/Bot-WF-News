package main

import (
	"bufio"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	wflog "warframe-log"
)

type Config struct {
	WebhookURL   string            `json:"webhook_url"`
	PollInterval int               `json:"poll_interval"` // in hours for archon hunt
	ArchonRoles  map[string]string `json:"archon_roles"`
}

type ArchonHuntBot struct {
	config     *Config
	httpClient *http.Client

	// lastHuntID is the hunt already announced. Each weekly hunt has its own
	// id (LiteSorties._id, checked on both sources), so it is the dedup key.
	lastHuntID string

	// lastArchonDay is the former state (day of the year of the last post),
	// kept only to migrate a running install without re-announcing the
	// current hunt. Never written again.
	lastArchonDay int

	dryRun bool
	force  bool // announce the current hunt even if already announced, for testing
}

func main() {
	// Journal structure sur disque, en plus du flux systemd. Installe en
	// premier: tout ce qui suit doit y etre capture.
	defer wflog.Init("archon", wflog.Dir(), wflog.Retention()).Close()

	dryRun := flag.Bool("dry-run", false, "log what would be posted without sending to Discord")
	once := flag.Bool("once", false, "run a single check then exit")
	force := flag.Bool("force", false, "announce the current hunt even if already announced, for testing")
	flag.Parse()

	config, err := loadConfiguration()
	if err != nil {
		log.Fatalf("Failed to load configuration: %v", err)
	}

	bot := &ArchonHuntBot{
		config:     config,
		httpClient: &http.Client{Timeout: 30 * time.Second},
		dryRun:     *dryRun,
		force:      *force,
	}

	bot.loadSeenData()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	sigChan := make(chan os.Signal, 1)
	signal.Notify(sigChan, syscall.SIGINT, syscall.SIGTERM)

	go func() {
		<-sigChan
		log.Println("Shutdown signal received, stopping bot...")
		cancel()
	}()

	log.Println("🏹 Starting Archon Hunt Bot...")
	if bot.dryRun {
		log.Println("🧪 Dry-run mode: no Discord message will be sent")
	}
	if bot.force {
		log.Println("⏩ Force mode: the current hunt is announced even if already announced")
	}

	if *once {
		bot.checkArchonHunt(ctx)
		log.Println("🛑 Archon Hunt Bot stopped (single run)")
		return
	}

	bot.run(ctx)
	log.Println("🛑 Archon Hunt Bot stopped")
}

func loadConfiguration() (*Config, error) {
	loadEnvFile()

	config := &Config{
		// Hourly. The former 24 h cadence, anchored on the process start time,
		// made a single failed Monday check lose the whole week (the next try
		// was on Tuesday), and the post time drifted with every restart
		// (10:07, 14:30, 12:16 UTC in Oct-Nov 2026). A new hunt is now
		// announced within the hour following the Monday 00:00 UTC reset.
		PollInterval: 1,
		ArchonRoles:  make(map[string]string),
	}

	config.WebhookURL = os.Getenv("ARCHON_HUNT_WEBHOOK_URL")
	if config.WebhookURL == "" {
		return nil, fmt.Errorf("ARCHON_HUNT_WEBHOOK_URL environment variable is required")
	}

	if interval := os.Getenv("ARCHON_POLL_INTERVAL_HOURS"); interval != "" {
		if i, err := strconv.Atoi(interval); err == nil && i > 0 {
			config.PollInterval = i
		}
	}

	// Load JSON config override from main config.json first
	if file, err := os.Open(configPath()); err == nil {
		defer file.Close()
		var mainConfig struct {
			ArchonRoles map[string]string `json:"archon_roles"`
		}
		if err := json.NewDecoder(file).Decode(&mainConfig); err == nil {
			if len(mainConfig.ArchonRoles) > 0 {
				config.ArchonRoles = mainConfig.ArchonRoles
			}
		}
	}

	// Load dedicated archon config (takes priority over main config)
	if file, err := os.Open("archon-config.json"); err == nil {
		defer file.Close()
		if err := json.NewDecoder(file).Decode(config); err != nil {
			log.Printf("Warning: Failed to parse archon-config.json: %v", err)
		}
	}

	return config, nil
}

func (bot *ArchonHuntBot) run(ctx context.Context) {
	ticker := time.NewTicker(time.Duration(bot.config.PollInterval) * time.Hour)
	defer ticker.Stop()

	// Check immediately on startup
	bot.checkArchonHunt(ctx)

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			bot.checkArchonHunt(ctx)
		}
	}
}

func (bot *ArchonHuntBot) checkArchonHunt(ctx context.Context) {
	wflog.Trace("🔍 Checking Archon Hunt...")

	archonHunt, err := bot.fetchArchonHunt(ctx)
	if err != nil {
		log.Printf("❌ Error fetching Archon Hunt: %v", err)
		return
	}
	bot.process(archonHunt, time.Now())
}

// process announces a hunt once. Split from checkArchonHunt so the decision
// can be tested without the network.
func (bot *ArchonHuntBot) process(hunt *ArchonHunt, now time.Time) {
	if hunt == nil || hunt.ID == "" || !hunt.IsActive(now) {
		log.Println("ℹ️ No active Archon Hunt")
		return
	}

	if !bot.force {
		if hunt.ID == bot.lastHuntID {
			wflog.Trace("ℹ️ Archon Hunt %s deja annoncee", hunt.ID)
			return
		}
		if bot.announcedByFormerState(hunt) {
			log.Printf("ℹ️ Archon Hunt %s deja annoncee (ancien format d'etat), reprise sans renvoi", hunt.ID)
			bot.lastHuntID = hunt.ID
			bot.saveSeenData()
			return
		}
	}

	// Only record the hunt once the message actually reached Discord, so a
	// delivery failure is retried at the next hourly check instead of being
	// swallowed for the week.
	if err := bot.sendArchonHuntNotification(hunt); err != nil {
		log.Printf("❌ Archon Hunt non livre, il sera retente: %v", err)
		return
	}

	bot.lastHuntID = hunt.ID
	bot.saveSeenData()
}

// announcedByFormerState migrates the former state, which only stored the day
// of the year of the last Monday post. That post belongs to the hunt that
// started that same Monday at 00:00 UTC (the VPS runs in UTC), so a matching
// day means the current hunt was already announced. Without this, the first
// start after the upgrade would repost the recap of a hunt already announced.
func (bot *ArchonHuntBot) announcedByFormerState(hunt *ArchonHunt) bool {
	if bot.lastHuntID != "" || bot.lastArchonDay == 0 {
		return false
	}
	activation, err := time.Parse(time.RFC3339, hunt.Activation)
	if err != nil {
		return false
	}
	return activation.UTC().YearDay() == bot.lastArchonDay
}

func loadEnvFile() {
	file, err := os.Open(".env")
	if err != nil {
		return // pas de .env local: on garde l'environnement herite de l'orchestrateur
	}
	defer file.Close()

	log.Println("📄 .env local charge — il surcharge l'environnement herite de l'orchestrateur")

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

// archonState is the content of last_archon_day.json. The file name is kept so
// a running install is migrated in place: last_archon_day is the former
// format, only read (see announcedByFormerState).
type archonState struct {
	LastHuntID    string `json:"last_hunt_id,omitempty"`
	LastArchonDay int    `json:"last_archon_day,omitempty"`
}

func (bot *ArchonHuntBot) loadSeenData() {
	if file, err := os.Open("last_archon_day.json"); err == nil {
		defer file.Close()
		var data archonState
		if err := json.NewDecoder(file).Decode(&data); err == nil {
			bot.lastHuntID = data.LastHuntID
			bot.lastArchonDay = data.LastArchonDay
		}
	}
}

func (bot *ArchonHuntBot) saveSeenData() {
	if bot.dryRun {
		return // un test a blanc ne doit rien persister
	}

	if file, err := os.Create("last_archon_day.json"); err == nil {
		defer file.Close()
		if err := json.NewEncoder(file).Encode(archonState{LastHuntID: bot.lastHuntID}); err != nil {
			log.Printf("Warning: failed to persist last archon hunt: %v", err)
		}
	}
}

// configPath returns the shared config.json handed down by the orchestrator via
// WF_CONFIG_PATH, or the local file when the bot is run standalone.
func configPath() string {
	if path := os.Getenv("WF_CONFIG_PATH"); path != "" {
		return path
	}
	return "config.json"
}

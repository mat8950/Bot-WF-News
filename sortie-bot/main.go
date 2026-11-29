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
	WebhookURL   string    `json:"webhook_url"`
	PollInterval int       `json:"poll_interval"` // seconds
	PingRoles    PingRoles `json:"ping_roles"`
}

type PingRoles struct {
	General  string            `json:"general"`
	Factions map[string]string `json:"factions"` // role per sortie faction
}

type SortieBot struct {
	config       *Config
	httpClient   *http.Client
	lastSortieID string // only one sortie runs at a time: no map, no unbounded file
	dryRun       bool
}

func main() {
	// Journal structure sur disque, en plus du flux systemd. Installe en
	// premier: tout ce qui suit doit y etre capture.
	defer wflog.Init("sortie", wflog.Dir(), wflog.Retention()).Close()

	dryRun := flag.Bool("dry-run", false, "log what would be posted without sending to Discord")
	once := flag.Bool("once", false, "run a single check then exit")
	flag.Parse()

	config, err := loadConfiguration(*dryRun)
	if err != nil {
		log.Fatalf("Failed to load configuration: %v", err)
	}

	bot := &SortieBot{
		config:     config,
		httpClient: &http.Client{Timeout: 30 * time.Second},
		dryRun:     *dryRun,
	}

	bot.loadSeenData()

	log.Println("🎯 Starting Sortie Bot...")
	if bot.dryRun {
		log.Println("🧪 Dry-run mode: no Discord message will be sent")
	}
	log.Printf("⚙️ Intervalle: %ds", config.PollInterval)

	if !config.PingRoles.any() {
		log.Println("⚠️ Aucun role configure dans ping_roles: les alertes partiront sans mention")
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	sigChan := make(chan os.Signal, 1)
	signal.Notify(sigChan, syscall.SIGINT, syscall.SIGTERM)

	go func() {
		<-sigChan
		log.Println("Shutdown signal received, stopping bot...")
		cancel()
	}()

	if *once {
		bot.checkSortie(ctx)
		log.Println("🛑 Sortie Bot stopped (single run)")
		return
	}

	bot.run(ctx)
	log.Println("🛑 Sortie Bot stopped")
}

// any reports whether at least one role ID is configured.
func (p PingRoles) any() bool {
	if p.General != "" {
		return true
	}
	for _, roleID := range p.Factions {
		if roleID != "" {
			return true
		}
	}
	return false
}

func loadConfiguration(dryRun bool) (*Config, error) {
	loadEnvFile()

	config := &Config{
		PollInterval: 3600, // the sortie rotates once a day at 16:00 UTC
		PingRoles:    PingRoles{Factions: make(map[string]string)},
	}

	envWebhook := os.Getenv("SORTIE_WEBHOOK_URL")

	if interval := os.Getenv("SORTIE_POLL_INTERVAL_SECONDS"); interval != "" {
		if i, err := strconv.Atoi(interval); err == nil && i > 0 {
			config.PollInterval = i
		}
	}

	// Decoded straight onto the defaults: an absent key keeps its default.
	if raw, err := os.ReadFile(configPath()); err == nil {
		var mainConfig struct {
			SortieConfig json.RawMessage `json:"sortie_config"`
		}
		if err := json.Unmarshal(raw, &mainConfig); err != nil {
			log.Printf("Warning: Failed to parse config.json: %v", err)
		} else if len(mainConfig.SortieConfig) > 0 {
			if err := json.Unmarshal(mainConfig.SortieConfig, config); err != nil {
				log.Printf("Warning: Failed to parse sortie_config: %v", err)
			}
		}
	}

	// An empty webhook_url in the JSON must never clobber the environment.
	if config.WebhookURL == "" {
		config.WebhookURL = envWebhook
	}

	if err := config.validate(); err != nil {
		return nil, err
	}

	if !dryRun && (config.WebhookURL == "" || strings.Contains(config.WebhookURL, "YOUR_")) {
		return nil, fmt.Errorf("SORTIE_WEBHOOK_URL environment variable is required (or use -dry-run)")
	}

	return config, nil
}

func (c *Config) validate() error {
	// time.NewTicker panics on a non-positive duration.
	if c.PollInterval <= 0 {
		return fmt.Errorf("poll_interval must be > 0 seconds (got %d)", c.PollInterval)
	}
	return nil
}

func (bot *SortieBot) run(ctx context.Context) {
	ticker := time.NewTicker(time.Duration(bot.config.PollInterval) * time.Second)
	defer ticker.Stop()

	bot.checkSortie(ctx)

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			bot.checkSortie(ctx)
		}
	}
}

func (bot *SortieBot) checkSortie(ctx context.Context) {
	sortie, err := bot.fetchSortie(ctx)
	if err != nil {
		log.Printf("❌ Error fetching sortie: %v", err)
		return
	}

	if sortie.ID == "" || len(sortie.Variants) == 0 {
		log.Println("ℹ️ Sortie vide ou incomplete, rien a poster")
		return
	}

	if sortie.ID == bot.lastSortieID {
		return
	}

	log.Printf("🔍 Sortie du jour: %s (%s), %d missions",
		sortie.Boss, sortie.Faction, len(sortie.Variants))

	// Only mark it as seen once it actually reached Discord.
	if err := bot.sendSortieNotification(sortie); err != nil {
		log.Printf("❌ Sortie non livree, elle sera retentee: %v", err)
		return
	}

	bot.lastSortieID = sortie.ID
	bot.saveSeenData()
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

type seenState struct {
	LastSortieID string `json:"last_sortie_id"`
}

func (bot *SortieBot) loadSeenData() {
	file, err := os.Open("seen_sorties.json")
	if err != nil {
		return
	}
	defer file.Close()

	var state seenState
	if err := json.NewDecoder(file).Decode(&state); err != nil {
		log.Println("Warning: Failed to load seen sortie")
		return
	}
	bot.lastSortieID = state.LastSortieID
}

// saveSeenData records only the sortie just delivered. One sortie runs at a
// time, so a single id is enough and the file can never grow.
func (bot *SortieBot) saveSeenData() {
	if bot.dryRun {
		return // un test a blanc ne doit rien persister
	}

	if file, err := os.Create("seen_sorties.json"); err == nil {
		defer file.Close()
		if err := json.NewEncoder(file).Encode(seenState{LastSortieID: bot.lastSortieID}); err != nil {
			log.Printf("Warning: failed to persist dedup state: %v", err)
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

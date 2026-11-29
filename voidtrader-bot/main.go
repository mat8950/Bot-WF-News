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
	WebhookURL         string    `json:"webhook_url"`
	PollInterval       int       `json:"poll_interval"`        // seconds
	AdvanceNoticeHours int       `json:"advance_notice_hours"` // 0 disables the heads-up
	NotifyOnArrival    bool      `json:"notify_on_arrival"`
	PingRoles          PingRoles `json:"ping_roles"`
}

type PingRoles struct {
	General string `json:"general"`
}

type VoidTraderBot struct {
	config     *Config
	httpClient *http.Client
	seenEvents map[string]bool
	dryRun     bool
	now        func() time.Time // overridable for -at testing
}

// parseAt accepts either unix seconds or an RFC3339 timestamp.
func parseAt(value string) (time.Time, error) {
	if ts, err := strconv.ParseInt(value, 10, 64); err == nil {
		return time.Unix(ts, 0), nil
	}
	parsed, err := time.Parse(time.RFC3339, value)
	if err != nil {
		return time.Time{}, fmt.Errorf("expected unix seconds or RFC3339, got %q", value)
	}
	return parsed, nil
}

func main() {
	// Journal structure sur disque, en plus du flux systemd. Installe en
	// premier: tout ce qui suit doit y etre capture.
	defer wflog.Init("voidtrader", wflog.Dir(), wflog.Retention()).Close()

	dryRun := flag.Bool("dry-run", false, "log what would be posted without sending to Discord")
	once := flag.Bool("once", false, "run a single check then exit")
	at := flag.String("at", "", "pretend it is this time (unix seconds or RFC3339), for testing")
	flag.Parse()

	config, err := loadConfiguration(*dryRun)
	if err != nil {
		log.Fatalf("Failed to load configuration: %v", err)
	}

	bot := &VoidTraderBot{
		config:     config,
		httpClient: &http.Client{Timeout: 30 * time.Second},
		seenEvents: make(map[string]bool),
		dryRun:     *dryRun,
		now:        time.Now,
	}

	if *at != "" {
		fixed, err := parseAt(*at)
		if err != nil {
			log.Fatalf("Invalid -at value: %v", err)
		}
		bot.now = func() time.Time { return fixed }
		log.Printf("🕐 Simulating time %s", fixed.Local().Format("Mon 02 Jan 15:04 MST"))
	}

	bot.loadSeenData()

	log.Println("🛒 Starting Void Trader Bot...")
	if bot.dryRun {
		log.Println("🧪 Dry-run mode: no Discord message will be sent")
	}
	log.Printf("⚙️ Preavis: %dh | notif a l'arrivee: %t | intervalle: %ds",
		config.AdvanceNoticeHours, config.NotifyOnArrival, config.PollInterval)

	if config.PingRoles.General == "" {
		log.Println("⚠️ Aucun role dans ping_roles.general: les alertes partiront sans mention")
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
		bot.checkVoidTrader(ctx)
		log.Println("🛑 Void Trader Bot stopped (single run)")
		return
	}

	bot.run(ctx)
	log.Println("🛑 Void Trader Bot stopped")
}

func loadConfiguration(dryRun bool) (*Config, error) {
	loadEnvFile()

	config := &Config{
		PollInterval:       1800, // 30 min: Baro moves every two weeks, no need to hammer
		AdvanceNoticeHours: 24,
		NotifyOnArrival:    true,
	}

	envWebhook := os.Getenv("VOIDTRADER_WEBHOOK_URL")

	if interval := os.Getenv("VOIDTRADER_POLL_INTERVAL_SECONDS"); interval != "" {
		if i, err := strconv.Atoi(interval); err == nil && i > 0 {
			config.PollInterval = i
		}
	}

	// Decoded straight onto the defaults: an absent key keeps its default.
	if raw, err := os.ReadFile(configPath()); err == nil {
		var mainConfig struct {
			VoidTraderConfig json.RawMessage `json:"voidtrader_config"`
		}
		if err := json.Unmarshal(raw, &mainConfig); err != nil {
			log.Printf("Warning: Failed to parse config.json: %v", err)
		} else if len(mainConfig.VoidTraderConfig) > 0 {
			if err := json.Unmarshal(mainConfig.VoidTraderConfig, config); err != nil {
				log.Printf("Warning: Failed to parse voidtrader_config: %v", err)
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
		return nil, fmt.Errorf("VOIDTRADER_WEBHOOK_URL environment variable is required (or use -dry-run)")
	}

	return config, nil
}

func (c *Config) validate() error {
	// time.NewTicker panics on a non-positive duration.
	if c.PollInterval <= 0 {
		return fmt.Errorf("poll_interval must be > 0 seconds (got %d)", c.PollInterval)
	}
	if c.AdvanceNoticeHours < 0 {
		return fmt.Errorf("advance_notice_hours must be >= 0 (got %d)", c.AdvanceNoticeHours)
	}
	return nil
}

func (bot *VoidTraderBot) run(ctx context.Context) {
	ticker := time.NewTicker(time.Duration(bot.config.PollInterval) * time.Second)
	defer ticker.Stop()

	bot.checkVoidTrader(ctx)

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			bot.checkVoidTrader(ctx)
		}
	}
}

func (bot *VoidTraderBot) checkVoidTrader(ctx context.Context) {
	trader, err := bot.fetchVoidTrader(ctx)
	if err != nil {
		log.Printf("❌ Error fetching void trader: %v", err)
		return
	}
	bot.process(trader)
}

// process decides, sends and records. Split from checkVoidTrader so the dedup
// path can be tested without the network.
func (bot *VoidTraderBot) process(trader *VoidTrader) {
	notification := bot.decideNotification(trader, bot.now())
	if notification == nil {
		log.Printf("ℹ️ %s: rien a signaler (arrive %s)",
			trader.Character, trader.Activation)
		return
	}

	if bot.seenEvents[notification.Key] {
		// Heartbeat only: the bot used to return here without a word, which is
		// how three months of skipped visits went unnoticed.
		wflog.Trace("ℹ️ %s deja annonce (%s)", notification.Kind, notification.Key)
		return
	}

	// Only mark the event as seen once it actually reached Discord.
	if err := bot.sendNotification(notification); err != nil {
		log.Printf("❌ Notification non livree, elle sera retentee: %v", err)
		return
	}

	bot.seenEvents[notification.Key] = true
	bot.forgetOtherVisits(notification.Visit)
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

func (bot *VoidTraderBot) loadSeenData() {
	if file, err := os.Open("seen_voidtrader.json"); err == nil {
		defer file.Close()
		if err := json.NewDecoder(file).Decode(&bot.seenEvents); err != nil {
			log.Println("Warning: Failed to load seen void trader events")
		}
	}
}

func (bot *VoidTraderBot) saveSeenData() {
	if bot.dryRun {
		return // un test a blanc ne doit rien persister
	}

	if file, err := os.Create("seen_voidtrader.json"); err == nil {
		defer file.Close()
		if err := json.NewEncoder(file).Encode(bot.seenEvents); err != nil {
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

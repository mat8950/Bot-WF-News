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

// Quiet-hour behaviours: what to post when no ping-worthy mission is due.
const (
	QuietNone      = "none"        // stay silent
	QuietSilentAll = "silent_all"  // one pingless embed every hour
	QuietBTierOnly = "b_tier_only" // pingless embed only when the live mission is B tier
)

// Upcoming-list behaviours.
const (
	UpcomingNone     = "none"
	UpcomingAll      = "all"       // the next N slots, whatever their tier
	UpcomingHighTier = "high_tier" // only the next N ping-worthy slots
)

type Config struct {
	WebhookURL          string              `json:"webhook_url"`
	PlanningWebhookURL  string              `json:"planning_webhook_url"` // optional, empty disables the planning message
	PollInterval        int                 `json:"poll_interval"`        // in seconds for arbitration
	WatchedNodes        []string            `json:"watched_nodes"`
	WatchedMissionTypes []string            `json:"watched_mission_types"`
	WatchedEnemies      []string            `json:"watched_enemies"`
	Tiers               map[string][]string `json:"tiers"`
	PingTiers           []string            `json:"ping_tiers"`           // tiers worth a role mention
	AdvanceNoticeHours  int                 `json:"advance_notice_hours"` // how many slots ahead to warn
	PingOnStart         bool                `json:"ping_on_start"`        // ping again when the mission actually starts
	QuietMode           string              `json:"quiet_mode"`
	UpcomingDisplay     string              `json:"upcoming_display"`
	UpcomingCount       int                 `json:"upcoming_count"`
	PingRoles           PingRoles           `json:"ping_roles"`
}

type PingRoles struct {
	General      string            `json:"general"`       // Always pinged when a ping is due
	Tiers        map[string]string `json:"tiers"`         // Role per tier
	MissionTypes map[string]string `json:"mission_types"` // Role per mission type
	Nodes        map[string]string `json:"nodes"`         // Role per specific node
	Enemies      map[string]string `json:"enemies"`       // Role per faction
}

// any reports whether at least one role ID is configured.
func (p PingRoles) any() bool {
	if p.General != "" {
		return true
	}
	for _, group := range []map[string]string{p.Tiers, p.MissionTypes, p.Nodes, p.Enemies} {
		for _, roleID := range group {
			if roleID != "" {
				return true
			}
		}
	}
	return false
}

type ArbitrationBot struct {
	config           *Config
	httpClient       *http.Client
	seenArbitrations map[string]bool
	schedule         []ScheduleEntry
	solNodes         map[string]SolNode
	tierByNode       map[string]string
	dataFetchedAt    time.Time
	planningSlot     int64 // start of the last slot rendered in the planning message
	calendarSlot     int64 // idem pour le calendrier
	dryRun           bool
	now              func() time.Time // overridable for -at testing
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
	defer wflog.Init("arbitration", wflog.Dir(), wflog.Retention()).Close()

	dryRun := flag.Bool("dry-run", false, "resolve and log notifications without posting to Discord")
	once := flag.Bool("once", false, "run a single check then exit")
	at := flag.String("at", "", "pretend it is this time (unix seconds or RFC3339), for testing a given slot")
	calendar := flag.String("calendar", "", "ecrit le calendrier de la semaine de ce jour (AAAA-MM-JJ) en PNG puis s'arrete")
	flag.Parse()

	config, err := loadConfiguration(*dryRun || *calendar != "")
	if err != nil {
		log.Fatalf("Failed to load configuration: %v", err)
	}

	bot := &ArbitrationBot{
		config:           config,
		httpClient:       &http.Client{Timeout: 30 * time.Second},
		seenArbitrations: make(map[string]bool),
		solNodes:         make(map[string]SolNode),
		tierByNode:       tierIndex(config.Tiers),
		dryRun:           *dryRun,
		now:              time.Now,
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

	log.Println("🎲 Starting Arbitration Bot...")
	if bot.dryRun {
		log.Println("🧪 Dry-run mode: no Discord message will be sent")
	}
	log.Printf("⚙️ Ping tiers: %s | preavis: %dh | ping au demarrage: %t | heures creuses: %s",
		strings.Join(config.PingTiers, ","), config.AdvanceNoticeHours, config.PingOnStart, config.QuietMode)

	if len(config.PingTiers) > 0 && !config.PingRoles.any() {
		log.Println("⚠️ Aucun role configure dans ping_roles: les alertes partiront sans mention")
	}

	// Loaded before the shutdown context exists, so this fatal path cannot skip
	// a pending defer. The HTTP client's own timeout keeps it bounded.
	if err := bot.refreshStaticData(context.Background()); err != nil {
		log.Fatalf("Failed to load arbitration data: %v", err)
	}

	if *calendar != "" {
		if err := bot.writeCalendar(*calendar); err != nil {
			log.Fatalf("Calendrier non genere: %v", err)
		}
		return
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
		bot.checkArbitration(ctx)
		bot.updateCalendar()
		bot.updatePlanning()
		log.Println("🛑 Arbitration Bot stopped (single run)")
		return
	}

	bot.run(ctx)
	log.Println("🛑 Arbitration Bot stopped")
}

func loadConfiguration(dryRun bool) (*Config, error) {
	loadEnvFile()

	config := &Config{
		PollInterval:        60, // default 60 seconds, arbitrations rotate hourly
		WatchedNodes:        []string{},
		WatchedMissionTypes: []string{},
		WatchedEnemies:      []string{},
		Tiers:               defaultTiers,
		PingTiers:           []string{"S", "A"},
		AdvanceNoticeHours:  1,
		PingOnStart:         true,
		QuietMode:           QuietBTierOnly,
		UpcomingDisplay:     UpcomingHighTier,
		UpcomingCount:       3,
		PingRoles: PingRoles{
			General:      "",
			Tiers:        make(map[string]string),
			MissionTypes: make(map[string]string),
			Nodes:        make(map[string]string),
			Enemies:      make(map[string]string),
		},
	}

	envWebhook := os.Getenv("ARBITRATION_WEBHOOK_URL")

	if interval := os.Getenv("ARBITRATION_POLL_INTERVAL_SECONDS"); interval != "" {
		if i, err := strconv.Atoi(interval); err == nil && i > 0 {
			config.PollInterval = i
		}
	}

	// Both config files are decoded straight onto the defaults: keys that are
	// absent from the JSON simply keep their default value.
	if raw, err := os.ReadFile(configPath()); err == nil {
		var mainConfig struct {
			ArbitrationConfig json.RawMessage `json:"arbitration_config"`
		}
		if err := json.Unmarshal(raw, &mainConfig); err != nil {
			log.Printf("Warning: Failed to parse config.json: %v", err)
		} else if len(mainConfig.ArbitrationConfig) > 0 {
			if err := json.Unmarshal(mainConfig.ArbitrationConfig, config); err != nil {
				log.Printf("Warning: Failed to parse arbitration_config: %v", err)
			}
		}
	}

	// Dedicated arbitration config takes priority over the main one.
	if raw, err := os.ReadFile("arbitration-config.json"); err == nil {
		if err := json.Unmarshal(raw, config); err != nil {
			log.Printf("Warning: Failed to parse arbitration-config.json: %v", err)
		}
	}

	// An empty "webhook_url" in the JSON must never clobber the environment the
	// orchestrator handed down: the JSON only wins when it actually holds a value.
	if config.WebhookURL == "" {
		config.WebhookURL = envWebhook
	}
	if config.PlanningWebhookURL == "" {
		// Pas de suffixe _WEBHOOK_URL : le watchdog diffuse ses incidents a toutes
		// les variables qui le portent, et ce salon ne doit contenir que le planning.
		config.PlanningWebhookURL = os.Getenv("ARBITRATION_PLANNING_WEBHOOK")
	}
	if strings.Contains(config.PlanningWebhookURL, "YOUR_") {
		config.PlanningWebhookURL = "" // placeholder left as is: planning disabled
	}

	if err := config.validate(); err != nil {
		return nil, err
	}

	if !dryRun && (config.WebhookURL == "" || strings.Contains(config.WebhookURL, "YOUR_")) {
		return nil, fmt.Errorf("ARBITRATION_WEBHOOK_URL environment variable is required (or use -dry-run)")
	}

	return config, nil
}

func (c *Config) validate() error {
	switch c.QuietMode {
	case QuietNone, QuietSilentAll, QuietBTierOnly:
	default:
		return fmt.Errorf("quiet_mode must be %q, %q or %q (got %q)",
			QuietNone, QuietSilentAll, QuietBTierOnly, c.QuietMode)
	}

	switch c.UpcomingDisplay {
	case UpcomingNone, UpcomingAll, UpcomingHighTier:
	default:
		return fmt.Errorf("upcoming_display must be %q, %q or %q (got %q)",
			UpcomingNone, UpcomingAll, UpcomingHighTier, c.UpcomingDisplay)
	}

	// time.NewTicker panics on a non-positive duration.
	if c.PollInterval <= 0 {
		return fmt.Errorf("poll_interval must be > 0 seconds (got %d)", c.PollInterval)
	}

	if c.AdvanceNoticeHours < 0 {
		return fmt.Errorf("advance_notice_hours must be >= 0 (got %d)", c.AdvanceNoticeHours)
	}
	if c.UpcomingCount < 0 {
		return fmt.Errorf("upcoming_count must be >= 0 (got %d)", c.UpcomingCount)
	}

	return nil
}

func (bot *ArbitrationBot) run(ctx context.Context) {
	ticker := time.NewTicker(time.Duration(bot.config.PollInterval) * time.Second)
	defer ticker.Stop()

	// Check immediately on startup
	bot.checkArbitration(ctx)
	bot.updateCalendar()
	bot.updatePlanning()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			// Refresh the schedule once a day so it never runs off the end
			if time.Since(bot.dataFetchedAt) > 24*time.Hour {
				if err := bot.refreshStaticData(ctx); err != nil {
					log.Printf("⚠️ Failed to refresh arbitration data: %v", err)
				}
			}
			bot.checkArbitration(ctx)
			bot.updateCalendar()
			bot.updatePlanning()
		}
	}
}

// checkArbitration posts at most one message per hourly slot.
func (bot *ArbitrationBot) checkArbitration(ctx context.Context) {
	current := bot.currentArbitration(bot.now())
	if current == nil {
		log.Println("⚠️ No arbitration found for the current time")
		return
	}

	key := current.Key()
	if bot.seenArbitrations[key] {
		return
	}

	log.Printf("🔍 Current arbitration: %s [%s] — %s (%s), ends %s",
		current.FullName(), tierLabel(bot.tierOf(current)), current.Type, current.Enemy,
		current.End.Local().Format("15:04"))

	notification := bot.decideNotification(current)
	if notification == nil {
		// Nothing to deliver, so the slot is settled: remember it rather than
		// re-evaluating the same decision every minute.
		bot.seenArbitrations[key] = true
		bot.saveSeenData()
		log.Println("ℹ️ Nothing worth posting for this slot")
		return
	}

	// Only mark the slot as seen once the message actually reached Discord.
	if err := bot.sendArbitrationNotification(notification); err != nil {
		log.Printf("❌ Arbitrage non livre, il sera retente: %v", err)
		return
	}

	bot.seenArbitrations[key] = true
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

func (bot *ArbitrationBot) loadSeenData() {
	if file, err := os.Open("seen_arbitrations.json"); err == nil {
		defer file.Close()
		if err := json.NewDecoder(file).Decode(&bot.seenArbitrations); err != nil {
			log.Println("Warning: Failed to load seen arbitrations")
		}
	}
}

// saveSeenData persists the dedup map, dropping entries older than a week so
// the file stays bounded (one arbitration per hour adds up fast).
func (bot *ArbitrationBot) saveSeenData() {
	if bot.dryRun {
		return // un test a blanc ne doit rien persister
	}

	cutoff := time.Now().Add(-7 * 24 * time.Hour).Unix()
	for key := range bot.seenArbitrations {
		parts := strings.SplitN(key, "-", 2)
		if ts, err := strconv.ParseInt(parts[0], 10, 64); err == nil && ts < cutoff {
			delete(bot.seenArbitrations, key)
		}
	}

	if file, err := os.Create("seen_arbitrations.json"); err == nil {
		defer file.Close()
		if err := json.NewEncoder(file).Encode(bot.seenArbitrations); err != nil {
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

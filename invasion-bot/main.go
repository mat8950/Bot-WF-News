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
	WebhookURL       string            `json:"webhook_url"`
	PollInterval     int               `json:"poll_interval"` // in minutes for invasions
	InvasionWebhooks map[string]string `json:"invasion_webhooks"`
	InvasionRoles    map[string]string `json:"invasion_roles"`
	GeneralRole      string            `json:"general_invasion_role"` // Optional general role for all invasions
}

// Registre des invasions annoncees. Une invasion peu jouee peut durer plusieurs
// jours : trente jours de garde, et une invasion encore en ligne n'est de toute
// facon jamais oubliee (voir wflog.Seen).
const (
	seenFile = "seen_invasions.json"
	seenKeep = 30 * 24 * time.Hour
)

type InvasionBot struct {
	config        *Config
	httpClient    *http.Client
	seenInvasions *wflog.Seen
	dryRun        bool
}

func main() {
	// Journal structure sur disque, en plus du flux systemd. Installe en
	// premier: tout ce qui suit doit y etre capture.
	defer wflog.Init("invasion", wflog.Dir(), wflog.Retention()).Close()

	dryRun := flag.Bool("dry-run", false, "log what would be posted without sending to Discord")
	once := flag.Bool("once", false, "run a single check then exit")
	flag.Parse()

	config, err := loadConfiguration()
	if err != nil {
		log.Fatalf("Failed to load configuration: %v", err)
	}

	bot := &InvasionBot{
		config:        config,
		httpClient:    &http.Client{Timeout: 30 * time.Second},
		seenInvasions: wflog.NewSeen(seenKeep),
		dryRun:        *dryRun,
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

	log.Println("⚔️ Starting Invasion Bot...")
	if bot.dryRun {
		log.Println("🧪 Dry-run mode: no Discord message will be sent")
	}

	if *once {
		bot.checkInvasions(ctx)
		log.Println("🛑 Invasion Bot stopped (single run)")
		return
	}

	bot.run(ctx)
	log.Println("🛑 Invasion Bot stopped")
}

func loadConfiguration() (*Config, error) {
	loadEnvFile()

	config := &Config{
		PollInterval:     10, // default 10 minutes for invasions
		InvasionWebhooks: make(map[string]string),
		InvasionRoles:    make(map[string]string),
	}

	config.WebhookURL = os.Getenv("INVASION_WEBHOOK_URL")
	if config.WebhookURL == "" {
		return nil, fmt.Errorf("INVASION_WEBHOOK_URL environment variable is required")
	}

	if interval := os.Getenv("INVASION_POLL_INTERVAL_MINUTES"); interval != "" {
		if i, err := strconv.Atoi(interval); err == nil && i > 0 {
			config.PollInterval = i
		}
	}

	// Only the invasion keys are read from the shared config.json. Decoding the
	// whole file onto Config let its legacy top-level "poll_interval": 300
	// (seconds, from the pre-orchestrator monolith) override the orchestrator's
	// INVASION_POLL_INTERVAL_MINUTES: read as minutes, the bot polled every five
	// hours instead of every five minutes (measured on the VPS on 2026-11-29:
	// checks at 01:16, 11:16, 16:16). A Catalyst + Forma invasion that appeared
	// at 16:30 would only have been seen at 21:16 — if it was still running.
	if file, err := os.Open(configPath()); err == nil {
		defer file.Close()
		var shared struct {
			InvasionWebhooks map[string]string `json:"invasion_webhooks"`
			InvasionRoles    map[string]string `json:"invasion_roles"`
			GeneralRole      string            `json:"general_invasion_role"`
		}
		if err := json.NewDecoder(file).Decode(&shared); err != nil {
			log.Printf("Warning: Failed to parse config.json: %v", err)
		} else {
			if shared.InvasionWebhooks != nil {
				config.InvasionWebhooks = shared.InvasionWebhooks
			}
			if shared.InvasionRoles != nil {
				config.InvasionRoles = shared.InvasionRoles
			}
			config.GeneralRole = shared.GeneralRole
			log.Printf("✅ Loaded config.json - invasion_roles: %d entries", len(config.InvasionRoles))
		}
	} else {
		log.Printf("⚠️  config.json not found: %v", err)
	}

	return config, nil
}

func (bot *InvasionBot) run(ctx context.Context) {
	// Printed at startup: a five-hour cadence ran for weeks unnoticed because
	// nothing ever said what the effective interval was.
	log.Printf("⏱️ Verification des invasions toutes les %d min", bot.config.PollInterval)

	ticker := time.NewTicker(time.Duration(bot.config.PollInterval) * time.Minute)
	defer ticker.Stop()

	// Check immediately on startup
	bot.checkInvasions(ctx)

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			bot.checkInvasions(ctx)
		}
	}
}

func (bot *InvasionBot) checkInvasions(ctx context.Context) {
	wflog.Trace("🔍 Checking invasions...")

	invasions, err := bot.fetchInvasions(ctx)
	if err != nil {
		log.Printf("❌ Error fetching invasions: %v", err)
		return
	}

	pruned := bot.forgetExpired(invasions, time.Now())

	newInvasions := bot.filterNewInvasions(invasions)
	if len(newInvasions) == 0 {
		if pruned > 0 {
			bot.saveSeenData()
		}
		wflog.Trace("ℹ️ No new valuable invasions found")
		return
	}

	// Only mark an invasion as seen once it actually reached Discord: marking it
	// regardless would swallow it forever on a delivery failure.
	sent := 0
	for _, invasion := range newInvasions {
		if err := bot.sendInvasionNotification(&invasion); err != nil {
			log.Printf("❌ Invasion %s non livree, elle sera retentee: %v", invasion.ID, err)
			continue
		}
		bot.seenInvasions.Add(invasion.ID, time.Now())
		sent++
	}

	if sent > 0 || pruned > 0 {
		bot.saveSeenData()
	}
	wflog.RecordDelivery(sent)
	log.Printf("📬 Sent %d/%d invasion notifications", sent, len(newInvasions))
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

func (bot *InvasionBot) loadSeenData() {
	seen, migrated, err := wflog.LoadSeen(seenFile, seenKeep, time.Now())
	if err != nil {
		log.Printf("⚠️ Registre des invasions illisible, il repart vide: %v", err)
	}
	bot.seenInvasions = seen
	if migrated > 0 {
		// Reecrit tout de suite au format date : sinon chaque redemarrage avant
		// la prochaine annonce repousserait la purge de ces entrees.
		log.Printf("🧹 Registre des invasions converti au format date: %d entree(s), oubliees %d j apres leur annonce",
			migrated, int(seenKeep.Hours()/24))
		bot.saveSeenData()
	}
}

// forgetExpired borne le registre a chaque cycle reussi : seuls les
// identifiants annonces depuis plus de seenKeep ET absents du flux courant sont
// oublies. Le flux complet compte, invasions terminees comprises : elles restent
// listees un moment, et les oublier trop tot ne coute rien mais ne sert a rien.
func (bot *InvasionBot) forgetExpired(invasions []Invasion, now time.Time) int {
	live := make([]string, 0, len(invasions))
	for _, inv := range invasions {
		live = append(live, inv.ID)
	}
	n := bot.seenInvasions.Prune(now, live)
	if n > 0 {
		wflog.Trace("🧹 %d invasion(s) oubliee(s) du registre, %d restante(s)", n, bot.seenInvasions.Len())
	}
	return n
}

func (bot *InvasionBot) saveSeenData() {
	if bot.dryRun {
		return // un test a blanc ne doit rien persister
	}

	if err := bot.seenInvasions.Save(seenFile); err != nil {
		log.Printf("Warning: failed to persist dedup state: %v", err)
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

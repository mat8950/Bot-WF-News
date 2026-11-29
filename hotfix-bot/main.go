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
	PollInterval int               `json:"poll_interval"` // in hours for hotfix
	HotfixRoles  map[string]string `json:"hotfix_roles"`
}

// Registre des hotfixes annonces. Le flux news garde des articles pendant des
// mois et le filtre n'a aucune limite d'age : un article encore present n'est
// donc jamais oublie (voir wflog.Seen), et les autres le sont 90 jours apres
// leur annonce.
const (
	seenFile = "seen_hotfixes.json"
	seenKeep = 90 * 24 * time.Hour
)

type HotfixBot struct {
	config       *Config
	httpClient   *http.Client
	seenHotfixes *wflog.Seen
	dryRun       bool
}

func main() {
	// Journal structure sur disque, en plus du flux systemd. Installe en
	// premier: tout ce qui suit doit y etre capture.
	defer wflog.Init("hotfix", wflog.Dir(), wflog.Retention()).Close()

	dryRun := flag.Bool("dry-run", false, "log what would be posted without sending to Discord")
	once := flag.Bool("once", false, "run a single check then exit")
	flag.Parse()

	config, err := loadConfiguration()
	if err != nil {
		log.Fatalf("Failed to load configuration: %v", err)
	}

	bot := &HotfixBot{
		config:       config,
		httpClient:   &http.Client{Timeout: 30 * time.Second},
		seenHotfixes: wflog.NewSeen(seenKeep),
		dryRun:       *dryRun,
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

	log.Println("🔥 Starting Hotfix Bot...")
	if bot.dryRun {
		log.Println("🧪 Dry-run mode: no Discord message will be sent")
	}

	if *once {
		bot.checkHotfixes(ctx)
		log.Println("🛑 Hotfix Bot stopped (single run)")
		return
	}

	bot.run(ctx)
	log.Println("🛑 Hotfix Bot stopped")
}

func loadConfiguration() (*Config, error) {
	loadEnvFile()

	config := &Config{
		PollInterval: 4, // default 4 hours for scheduled hotfix detection
		HotfixRoles:  make(map[string]string),
	}

	config.WebhookURL = os.Getenv("HOTFIX_WEBHOOK_URL")
	if config.WebhookURL == "" {
		return nil, fmt.Errorf("HOTFIX_WEBHOOK_URL environment variable is required")
	}

	if interval := os.Getenv("HOTFIX_POLL_INTERVAL_HOURS"); interval != "" {
		if i, err := strconv.Atoi(interval); err == nil && i > 0 {
			config.PollInterval = i
		}
	}

	// Load JSON config override from main config.json first
	if file, err := os.Open(configPath()); err == nil {
		defer file.Close()
		var mainConfig struct {
			HotfixRoles map[string]string `json:"hotfix_roles"`
		}
		if err := json.NewDecoder(file).Decode(&mainConfig); err == nil {
			if len(mainConfig.HotfixRoles) > 0 {
				config.HotfixRoles = mainConfig.HotfixRoles
			}
		}
	}

	// Load dedicated hotfix config (takes priority over main config)
	if file, err := os.Open("hotfix-config.json"); err == nil {
		defer file.Close()
		if err := json.NewDecoder(file).Decode(config); err != nil {
			log.Printf("Warning: Failed to parse hotfix-config.json: %v", err)
		}
	}

	return config, nil
}

func (bot *HotfixBot) run(ctx context.Context) {
	// Printed at startup, as for the invasion bot: the effective cadence must
	// be visible, not inferred from the config.
	log.Printf("⏱️ Verification des hotfixes toutes les %d h, a :15 UTC", bot.intervalHours())

	// Check immediately on startup, like every other bot: otherwise a restart
	// leaves the bot silent until the next slot.
	bot.checkHotfixes(ctx)

	for {
		// Calculate next execution time (every PollInterval hours at :15)
		now := time.Now()
		nextRun := bot.getNextScheduledTime(now)
		duration := nextRun.Sub(now)

		log.Printf("🕒 Next hotfix check scheduled for: %s (in %v)", nextRun.Format("15:04:05"), duration.Truncate(time.Second))

		// Wait until scheduled time
		timer := time.NewTimer(duration)

		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
			bot.checkHotfixes(ctx)
		}

		timer.Stop()
	}
}

func (bot *HotfixBot) checkHotfixes(ctx context.Context) {
	wflog.Trace("🔍 Checking for hotfixes...")

	news, err := bot.fetchNews(ctx)
	if err != nil {
		log.Printf("❌ Error fetching news: %v", err)
		return
	}

	pruned := bot.forgetExpired(news, time.Now())

	newHotfixes := bot.filterNewHotfixes(news)
	if len(newHotfixes) == 0 {
		if pruned > 0 {
			bot.saveSeenData()
		}
		wflog.Trace("ℹ️ No new hotfixes found")
		return
	}

	// Only mark a hotfix as seen once it actually reached Discord. Marking it
	// regardless would silently swallow it forever on a delivery failure.
	sent := 0
	for _, hotfix := range newHotfixes {
		if err := bot.sendHotfixNotification(&hotfix); err != nil {
			log.Printf("❌ Hotfix %s non livre, il sera retente: %v", hotfix.ID, err)
			continue
		}
		bot.seenHotfixes.Add(hotfix.ID, time.Now())
		sent++
	}

	if sent > 0 || pruned > 0 {
		bot.saveSeenData()
	}
	wflog.RecordDelivery(sent)
	log.Printf("📬 Sent %d/%d hotfix notifications", sent, len(newHotfixes))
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

func (bot *HotfixBot) loadSeenData() {
	seen, migrated, err := wflog.LoadSeen(seenFile, seenKeep, time.Now())
	if err != nil {
		log.Printf("⚠️ Registre des hotfixes illisible, il repart vide: %v", err)
	}
	bot.seenHotfixes = seen
	if migrated > 0 {
		// Reecrit tout de suite au format date : sinon chaque redemarrage avant
		// la prochaine annonce repousserait la purge de ces entrees.
		log.Printf("🧹 Registre des hotfixes converti au format date: %d entree(s), oubliees %d j apres leur annonce",
			migrated, int(seenKeep.Hours()/24))
		bot.saveSeenData()
	}
}

// forgetExpired borne le registre a chaque cycle reussi. Le flux complet
// compte, pas seulement les hotfixes : un article present dans le flux n'est
// jamais oublie, sinon il serait annonce une seconde fois.
func (bot *HotfixBot) forgetExpired(news []NewsItem, now time.Time) int {
	live := make([]string, 0, len(news))
	for _, item := range news {
		live = append(live, item.ID)
	}
	n := bot.seenHotfixes.Prune(now, live)
	if n > 0 {
		wflog.Trace("🧹 %d hotfix(es) oublie(s) du registre, %d restant(s)", n, bot.seenHotfixes.Len())
	}
	return n
}

func (bot *HotfixBot) saveSeenData() {
	if bot.dryRun {
		return // un test a blanc ne doit rien persister
	}

	if err := bot.seenHotfixes.Save(seenFile); err != nil {
		log.Printf("Warning: failed to persist dedup state: %v", err)
	}
}

// intervalHours est le pas entre deux verifications : hotfix_interval de
// orchestrator-config.json, transmis en HOTFIX_POLL_INTERVAL_HOURS. 4 h si
// rien n'est fourni.
func (bot *HotfixBot) intervalHours() int {
	if bot.config == nil || bot.config.PollInterval <= 0 {
		return 4
	}
	return bot.config.PollInterval
}

// getNextScheduledTime rend la prochaine verification : toutes les
// intervalHours() heures, a :15. Les creneaux sont alignes sur minuit UTC
// quand l'intervalle divise 24 (4 h : 00:15, 04:15, 08:15...).
//
// Jusqu'au 2026-11-29 le pas de 4 h etait code ici en dur : hotfix_interval
// etait lu, transmis au bot, charge dans PollInterval, puis ignore. La prod
// demandait 1 h et en faisait 4.
func (bot *HotfixBot) getNextScheduledTime(now time.Time) time.Time {
	step := time.Duration(bot.intervalHours()) * time.Hour

	// Truncate compte depuis l'instant zero de Go, un minuit UTC : pour un pas
	// qui divise 24 h, les creneaux tombent donc sur des heures rondes UTC.
	next := now.UTC().Truncate(step).Add(15 * time.Minute)
	for !next.After(now) {
		next = next.Add(step)
	}
	return next
}

// configPath returns the shared config.json handed down by the orchestrator via
// WF_CONFIG_PATH, or the local file when the bot is run standalone.
func configPath() string {
	if path := os.Getenv("WF_CONFIG_PATH"); path != "" {
		return path
	}
	return "config.json"
}

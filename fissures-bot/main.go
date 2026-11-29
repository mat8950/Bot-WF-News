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

	worldstate "warframe-worldstate"

	wflog "warframe-log"
)

type Config struct {
	WebhookURL          string    `json:"webhook_url"`
	PollInterval        int       `json:"poll_interval"` // in seconds for fissures
	WatchedNodes        []string  `json:"watched_nodes"`
	WatchedMissionTypes []string  `json:"watched_mission_types"`
	OnlySteelPath       bool      `json:"only_steel_path"`
	PingRoles           PingRoles `json:"ping_roles"`

	// StaleThresholdMinutes : retard tolere sur le worldstate de warframestat
	// avant de basculer sur la source Digital Extremes. Voir worldstate_de.go.
	// Le retard normal est de quelques minutes ; 10 laisse de la marge sans
	// laisser passer une panne comme celle du 2026-08-20 (94 min).
	StaleThresholdMinutes int `json:"stale_threshold_minutes"`

	// PrimaryRecheckMinutes espace les verifications de warframestat une fois
	// en repli. Mesure du 2026-08-21 : elle n'a ete exploitable que 18 minutes
	// sur 14 heures, et on lui demandait quand meme son etat chaque minute.
	PrimaryRecheckMinutes int `json:"primary_recheck_minutes"`
}

type PingRoles struct {
	General      string            `json:"general"`       // General Steel Path role (always pinged)
	MissionTypes map[string]string `json:"mission_types"` // Role per mission type
	Nodes        map[string]string `json:"nodes"`         // Role per specific node
}

// Registre des fissures annoncees. Une fissure dure quelques heures : une
// semaine de garde laisse une marge enorme, et une fissure encore en ligne
// n'est de toute facon jamais oubliee (voir wflog.Seen).
const (
	seenFile = "seen_fissures.json"
	seenKeep = 7 * 24 * time.Hour
)

type FissuresBot struct {
	config       *Config
	httpClient   *http.Client
	seenFissures *wflog.Seen
	dryRun       bool

	// forceSource court-circuite le choix automatique de source ("warframestat"
	// ou "de"). Sert au diagnostic, pas a la marche normale.
	forceSource string

	// ws porte la selection de source et la traduction du worldstate brut.
	ws *worldstate.Client

	// lastSource retient d'ou venaient les donnees du dernier cycle, pour
	// n'annoncer un changement de source qu'une fois.
	lastSource string
}

func main() {
	// Journal structure sur disque, en plus du flux systemd. Installe en
	// premier: tout ce qui suit doit y etre capture.
	defer wflog.Init("fissures", wflog.Dir(), wflog.Retention()).Close()

	dryRun := flag.Bool("dry-run", false, "log what would be posted without sending to Discord")
	once := flag.Bool("once", false, "run a single check then exit")
	source := flag.String("source", "", "forcer la source: warframestat | de (diagnostic)")
	flag.Parse()

	if *source != "" && *source != "warframestat" && *source != "de" {
		log.Fatalf("-source accepte 'warframestat' ou 'de', pas %q", *source)
	}

	config, err := loadConfiguration()
	if err != nil {
		log.Fatalf("Failed to load configuration: %v", err)
	}

	bot := &FissuresBot{
		config:       config,
		httpClient:   &http.Client{Timeout: 30 * time.Second},
		seenFissures: wflog.NewSeen(seenKeep),
		dryRun:       *dryRun,
		forceSource:  *source,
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

	log.Println("🔥 Starting Fissures Bot...")
	if bot.dryRun {
		log.Println("🧪 Dry-run mode: no Discord message will be sent")
	}

	bot.validateWatchedConfig(ctx)

	if *once {
		bot.checkFissures(ctx)
		log.Println("🛑 Fissures Bot stopped (single run)")
		return
	}

	bot.run(ctx)
	log.Println("🛑 Fissures Bot stopped")
}

func loadConfiguration() (*Config, error) {
	loadEnvFile()

	config := &Config{
		PollInterval:          60, // default 60 seconds for fissures
		StaleThresholdMinutes: 10,
		PrimaryRecheckMinutes: 10,
		WatchedNodes:          []string{},
		WatchedMissionTypes:   []string{},
		OnlySteelPath:         false,
		PingRoles: PingRoles{
			General:      "",
			MissionTypes: make(map[string]string),
			Nodes:        make(map[string]string),
		},
	}

	config.WebhookURL = os.Getenv("FISSURES_WEBHOOK_URL")
	if config.WebhookURL == "" {
		return nil, fmt.Errorf("FISSURES_WEBHOOK_URL environment variable is required")
	}

	if interval := os.Getenv("FISSURES_POLL_INTERVAL_SECONDS"); interval != "" {
		if i, err := strconv.Atoi(interval); err == nil && i > 0 {
			config.PollInterval = i
		}
	}

	// Load JSON config override from main config.json first
	if file, err := os.Open(configPath()); err == nil {
		defer file.Close()
		var mainConfig struct {
			FissuresConfig *Config `json:"fissures_config"`
		}
		if err := json.NewDecoder(file).Decode(&mainConfig); err == nil {
			if mainConfig.FissuresConfig != nil {
				// Override with main config values
				if mainConfig.FissuresConfig.WebhookURL != "" {
					config.WebhookURL = mainConfig.FissuresConfig.WebhookURL
				}
				if len(mainConfig.FissuresConfig.WatchedNodes) > 0 {
					config.WatchedNodes = mainConfig.FissuresConfig.WatchedNodes
				}
				if len(mainConfig.FissuresConfig.WatchedMissionTypes) > 0 {
					config.WatchedMissionTypes = mainConfig.FissuresConfig.WatchedMissionTypes
				}
				config.OnlySteelPath = mainConfig.FissuresConfig.OnlySteelPath
				if mainConfig.FissuresConfig.StaleThresholdMinutes > 0 {
					config.StaleThresholdMinutes = mainConfig.FissuresConfig.StaleThresholdMinutes
				}
				if mainConfig.FissuresConfig.PrimaryRecheckMinutes > 0 {
					config.PrimaryRecheckMinutes = mainConfig.FissuresConfig.PrimaryRecheckMinutes
				}
				if mainConfig.FissuresConfig.PingRoles.General != "" {
					config.PingRoles.General = mainConfig.FissuresConfig.PingRoles.General
				}
				if len(mainConfig.FissuresConfig.PingRoles.MissionTypes) > 0 {
					config.PingRoles.MissionTypes = mainConfig.FissuresConfig.PingRoles.MissionTypes
				}
				if len(mainConfig.FissuresConfig.PingRoles.Nodes) > 0 {
					config.PingRoles.Nodes = mainConfig.FissuresConfig.PingRoles.Nodes
				}
			}
		}
	}

	// Load dedicated fissures config (takes priority over main config)
	if file, err := os.Open("fissures-config.json"); err == nil {
		defer file.Close()
		if err := json.NewDecoder(file).Decode(config); err != nil {
			log.Printf("Warning: Failed to parse fissures-config.json: %v", err)
		}
	}

	return config, nil
}

func (bot *FissuresBot) run(ctx context.Context) {
	ticker := time.NewTicker(time.Duration(bot.config.PollInterval) * time.Second)
	defer ticker.Stop()

	// Check immediately on startup
	bot.checkFissures(ctx)

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			bot.checkFissures(ctx)
		}
	}
}

func (bot *FissuresBot) checkFissures(ctx context.Context) {
	wflog.Trace("🔍 Checking fissures...")

	fissures, source, err := bot.fetchFissures(ctx)
	if err != nil {
		log.Printf("❌ Error fetching fissures: %v", err)
		bot.lastSource = ""
		return
	}
	bot.noteSource(source)
	pruned := bot.forgetExpired(fissures, time.Now())

	newFissures := bot.filterNewFissures(fissures)
	if len(newFissures) == 0 {
		if pruned > 0 {
			bot.saveSeenData()
		}
		wflog.Trace("ℹ️ No new fissures found")
		return
	}

	// Only mark a fissure as seen once it actually reached Discord: marking it
	// regardless would swallow it forever on a delivery failure.
	sent := 0
	for _, fissure := range newFissures {
		if err := bot.sendFissureNotification(&fissure); err != nil {
			log.Printf("❌ Fissure %s non livree, elle sera retentee: %v", describeFissure(&fissure), err)
			continue
		}
		// Le detail est journalise : « Sent 2/2 » seul ne permettait pas de
		// repondre a « telle fissure a-t-elle ete annoncee ? » sans aller
		// chercher l'identifiant dans seen_fissures.json.
		log.Printf("📬 Fissure annoncee: %s", describeFissure(&fissure))
		bot.seenFissures.Add(fissure.ID, time.Now())
		sent++
	}

	if sent > 0 || pruned > 0 {
		bot.saveSeenData()
	}
	wflog.RecordDelivery(sent)
	log.Printf("📬 Sent %d/%d fissure notifications", sent, len(newFissures))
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

func (bot *FissuresBot) loadSeenData() {
	seen, migrated, err := wflog.LoadSeen(seenFile, seenKeep, time.Now())
	if err != nil {
		log.Printf("⚠️ Registre des fissures illisible, il repart vide: %v", err)
	}
	bot.seenFissures = seen
	if migrated > 0 {
		// Reecrit tout de suite au format date : sinon chaque redemarrage avant
		// la prochaine annonce repousserait la purge de ces entrees.
		log.Printf("🧹 Registre des fissures converti au format date: %d entree(s), oubliees %d j apres leur annonce",
			migrated, int(seenKeep.Hours()/24))
		bot.saveSeenData()
	}
}

// forgetExpired borne le registre a chaque cycle reussi : seuls les
// identifiants annonces depuis plus de seenKeep ET absents du flux courant sont
// oublies. Jusqu'au 2026-11-29 rien n'etait jamais retire (4 551 entrees).
func (bot *FissuresBot) forgetExpired(fissures []Fissure, now time.Time) int {
	live := make([]string, 0, len(fissures))
	for _, f := range fissures {
		live = append(live, f.ID)
	}
	n := bot.seenFissures.Prune(now, live)
	if n > 0 {
		wflog.Trace("🧹 %d fissure(s) oubliee(s) du registre, %d restante(s)", n, bot.seenFissures.Len())
	}
	return n
}

func (bot *FissuresBot) saveSeenData() {
	if bot.dryRun {
		return // un test a blanc ne doit rien persister
	}

	if err := bot.seenFissures.Save(seenFile); err != nil {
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

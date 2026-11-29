package main

// Watchdog — surveillance des sources et des canaux de diffusion.
//
// Raison d'etre, apprise le 2026-08-20 : api.warframestat.us a servi pendant
// 1 h 57 un worldstate fige, en HTTP 200, avec un JSON valide. Tous les bots ont
// decode normalement, n'ont rien trouve de neuf, et se sont tus. Rien ne
// distinguait cette panne d'une soiree calme — ni les logs, ni le code HTTP, ni
// meme la supervision officielle de WFCD, qui affichait « success » tout du long.
//
// Ce bot existe pour rendre ces pannes visibles. Il ne poste jamais de contenu
// de jeu : uniquement des incidents et leur retablissement.
//
// Deux regles de conception, contre le bruit :
//   - une alerte par incident, pas une par cycle (la panne du 20 aout aurait
//     produit 117 messages identiques a 60 s d'intervalle) ;
//   - un incident doit se confirmer sur plusieurs cycles avant d'etre annonce,
//     et son retablissement aussi, sinon un hoquet reseau declenche une alerte.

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
	// WebhookURL est le canal propre du watchdog. Obligatoire : sans lui, le
	// bot qui signale les pannes serait lui-meme muet.
	WebhookURL string `json:"webhook_url"`

	PollInterval int `json:"poll_interval"` // secondes

	// StaleThresholdMinutes : retard tolere sur un worldstate avant de le
	// declarer fige. Doit rester coherent avec celui du bot fissures.
	StaleThresholdMinutes int `json:"stale_threshold_minutes"`

	// FailuresBeforeAlert / SuccessesBeforeRecovery amortissent le clignotement.
	FailuresBeforeAlert     int `json:"failures_before_alert"`
	SuccessesBeforeRecovery int `json:"successes_before_recovery"`

	// Broadcast diffuse l'incident dans tous les salons distincts au lieu du
	// seul canal du watchdog. Demande explicitement : une panne doit se voir
	// la ou l'utilisateur regarde, pas dans un salon qu'il n'ouvre jamais.
	Broadcast bool `json:"broadcast"`

	// ClockDriftToleranceSeconds : ecart tolere entre l'horloge locale et
	// l'heure d'un serveur de reference. Au-dela, toute mesure de fraicheur
	// devient fausse — donc toutes les autres sondes avec elle.
	ClockDriftToleranceSeconds int `json:"clock_drift_tolerance_seconds"`

	// OrchestratorStatusPath : etat publie par l'orchestrateur. Vide = sonde
	// desactivee.
	OrchestratorStatusPath string `json:"orchestrator_status_path"`

	// OrchestratorStatusMaxAgeSeconds : au-dela, on considere que
	// l'orchestrateur ne publie plus, donc qu'il est mort ou bloque.
	OrchestratorStatusMaxAgeSeconds int `json:"orchestrator_status_max_age_seconds"`
}

// watchdogConfigFile est la forme du bloc "watchdog_config" dans config.json.
// Type distinct de Config uniquement pour que Broadcast puisse etre un
// pointeur, seul moyen en Go de distinguer « absent » de « false ».
type watchdogConfigFile struct {
	WebhookURL                      string `json:"webhook_url"`
	StaleThresholdMinutes           int    `json:"stale_threshold_minutes"`
	FailuresBeforeAlert             int    `json:"failures_before_alert"`
	SuccessesBeforeRecovery         int    `json:"successes_before_recovery"`
	Broadcast                       *bool  `json:"broadcast"`
	ClockDriftToleranceSeconds      int    `json:"clock_drift_tolerance_seconds"`
	OrchestratorStatusPath          string `json:"orchestrator_status_path"`
	OrchestratorStatusMaxAgeSeconds int    `json:"orchestrator_status_max_age_seconds"`
}

type WatchdogBot struct {
	config     *Config
	httpClient *http.Client
	dryRun     bool

	// state porte l'historique par sonde, persiste sur disque pour qu'un
	// redemarrage ne reannonce pas un incident deja annonce ni ne perde un
	// retablissement.
	state map[string]*checkState

	// channels : un webhook par salon distinct, resolu une fois au demarrage.
	channels []broadcastTarget
}

func main() {
	// Journal structure sur disque, en plus du flux systemd. Installe en
	// premier: tout ce qui suit doit y etre capture.
	defer wflog.Init("watchdog", wflog.Dir(), wflog.Retention()).Close()

	dryRun := flag.Bool("dry-run", false, "afficher les alertes sans les envoyer a Discord")
	once := flag.Bool("once", false, "un seul passage puis sortie")
	probe := flag.String("probe", "", "n'executer qu'une sonde (par identifiant)")
	flag.Parse()

	config, err := loadConfiguration()
	if err != nil {
		log.Fatalf("Configuration invalide: %v", err)
	}

	bot := &WatchdogBot{
		config:     config,
		httpClient: &http.Client{Timeout: 30 * time.Second},
		dryRun:     *dryRun,
		state:      make(map[string]*checkState),
	}

	bot.loadState()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	sigChan := make(chan os.Signal, 1)
	signal.Notify(sigChan, syscall.SIGINT, syscall.SIGTERM)
	go func() {
		<-sigChan
		log.Println("Signal d'arret recu, extinction...")
		cancel()
	}()

	log.Println("🩺 Demarrage du Watchdog...")
	if bot.dryRun {
		log.Println("🧪 Mode dry-run: aucun message ne partira vers Discord")
	}

	bot.resolveChannels(ctx)

	if *probe != "" {
		bot.runSingleProbe(ctx, *probe)
		return
	}

	if *once {
		bot.runChecks(ctx)
		log.Println("🛑 Watchdog arrete (passage unique)")
		return
	}

	bot.run(ctx)
	log.Println("🛑 Watchdog arrete")
}

func loadConfiguration() (*Config, error) {
	loadEnvFile()

	config := &Config{
		PollInterval:                    120,
		StaleThresholdMinutes:           10,
		FailuresBeforeAlert:             2,
		SuccessesBeforeRecovery:         2,
		Broadcast:                       true,
		ClockDriftToleranceSeconds:      60,
		OrchestratorStatusPath:          "../orchestrator-status.json",
		OrchestratorStatusMaxAgeSeconds: 300,
	}

	config.WebhookURL = os.Getenv("WATCHDOG_WEBHOOK_URL")

	if interval := os.Getenv("WATCHDOG_POLL_INTERVAL_SECONDS"); interval != "" {
		if i, err := strconv.Atoi(interval); err == nil && i > 0 {
			config.PollInterval = i
		}
	}

	if file, err := os.Open(configPath()); err == nil {
		defer file.Close()
		var mainConfig struct {
			WatchdogConfig *watchdogConfigFile `json:"watchdog_config"`
		}
		if err := json.NewDecoder(file).Decode(&mainConfig); err == nil && mainConfig.WatchdogConfig != nil {
			w := mainConfig.WatchdogConfig
			if w.WebhookURL != "" {
				config.WebhookURL = w.WebhookURL
			}
			if w.StaleThresholdMinutes > 0 {
				config.StaleThresholdMinutes = w.StaleThresholdMinutes
			}
			if w.FailuresBeforeAlert > 0 {
				config.FailuresBeforeAlert = w.FailuresBeforeAlert
			}
			if w.SuccessesBeforeRecovery > 0 {
				config.SuccessesBeforeRecovery = w.SuccessesBeforeRecovery
			}
			if w.ClockDriftToleranceSeconds > 0 {
				config.ClockDriftToleranceSeconds = w.ClockDriftToleranceSeconds
			}
			if w.OrchestratorStatusPath != "" {
				config.OrchestratorStatusPath = w.OrchestratorStatusPath
			}
			if w.OrchestratorStatusMaxAgeSeconds > 0 {
				config.OrchestratorStatusMaxAgeSeconds = w.OrchestratorStatusMaxAgeSeconds
			}
			// Broadcast est un pointeur : sans lui, une cle "broadcast" absente
			// du JSON se decoderait en false et desactiverait la diffusion en
			// silence, alors que l'intention par defaut est l'inverse.
			if w.Broadcast != nil {
				config.Broadcast = *w.Broadcast
			}
		}
	}

	// Applique en dernier, donc prioritaire sur config.json : ce chemin absolu
	// vient de l'orchestrateur, qui est seul a savoir ou il ecrit reellement.
	// Meme motif que WF_CONFIG_PATH. Le repli relatif ne sert qu'au lancement
	// manuel depuis le dossier du bot.
	if path := os.Getenv("WF_STATUS_PATH"); path != "" {
		config.OrchestratorStatusPath = path
	}

	// Un watchdog sans canal ne sert a rien. Mais contrairement aux bots de
	// contenu, celui-ci diffuse par nature : tant qu'il reste un salon a
	// alerter, il a un travail. Il demarre donc sans webhook dedie plutot que
	// de mourir en boucle — le cas ou personne n'aurait su qu'il est absent.
	if config.WebhookURL == "" {
		if !config.Broadcast || len(collectWebhooks()) == 0 {
			return nil, fmt.Errorf("aucun canal disponible: definir WATCHDOG_WEBHOOK_URL, ou activer broadcast avec au moins un autre webhook")
		}
		log.Println("⚠️  WATCHDOG_WEBHOOK_URL absent — diffusion dans les salons des autres bots uniquement")
	}

	return config, nil
}

func (bot *WatchdogBot) run(ctx context.Context) {
	ticker := time.NewTicker(time.Duration(bot.config.PollInterval) * time.Second)
	defer ticker.Stop()

	bot.runChecks(ctx)

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			bot.runChecks(ctx)
		}
	}
}

// runChecks execute toutes les sondes puis confie les resultats a la machine a
// etats, qui decide seule ce qui merite un message.
func (bot *WatchdogBot) runChecks(ctx context.Context) {
	results := bot.probeAll(ctx)

	down := 0
	for _, r := range results {
		if r.Status != statusOK {
			down++
		}
	}
	// Un cycle sans anomalie n'apprend rien et revient toutes les deux minutes,
	// soit 720 lignes par jour pour dire que tout va bien. Il reste visible en
	// direct dans systemd, mais sort du journal structure. Des qu'une sonde
	// bronche, la ligne redevient une vraie entree.
	if down == 0 {
		wflog.Trace("🩺 %d sondes, 0 en anomalie", len(results))
	} else {
		log.Printf("🩺 %d sondes, %d en anomalie", len(results), down)
	}

	bot.reconcile(ctx, results)
}

func (bot *WatchdogBot) runSingleProbe(ctx context.Context, id string) {
	for _, r := range bot.probeAll(ctx) {
		if r.ID == id {
			log.Printf("%s %s — %s", r.Status.icon(), r.Label, r.Detail)
			return
		}
	}
	log.Printf("❌ sonde inconnue: %q", id)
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

// configPath renvoie le config.json partage transmis par l'orchestrateur via
// WF_CONFIG_PATH, ou le fichier local quand le bot tourne seul.
func configPath() string {
	if path := os.Getenv("WF_CONFIG_PATH"); path != "" {
		return path
	}
	return "config.json"
}

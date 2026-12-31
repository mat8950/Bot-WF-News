package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	wflog "warframe-log"
)

const (
	userAgent = "Warframe-Weekly-Bot/1.0"
	stateFile = "seen_weekly.json"
)

type Config struct {
	WebhookURL   string `json:"webhook_url"`   // salon general
	PollInterval int    `json:"poll_interval"` // secondes

	// ModuleWebhooks : salon propre a un module (circuit, calendar, acrithis).
	// Un module sans salon propre part dans le salon general.
	ModuleWebhooks map[string]string `json:"module_webhooks"`

	// AlsoGeneral envoie aussi dans le salon general les modules qui ont leur
	// propre salon.
	AlsoGeneral bool `json:"also_general"`

	// PingRoles : role a mentionner par module (circuit, calendar, acrithis).
	// Absent ou vide, le message part sans mention.
	PingRoles map[string]string `json:"ping_roles"`

	// LootRoles : role a mentionner quand un objet precis est annonce. Cle :
	// "kuva" partout, ou "acrithis:kuva" dans un seul module. `-loots` les liste.
	LootRoles map[string]string `json:"loot_roles"`
}

type WeeklyBot struct {
	config     *Config
	httpClient *http.Client
	seen       map[string]string // destination (target.Key) -> lundi de la derniere semaine annoncee
	lastError  map[string]string // module -> derniere erreur loguee
	now        func() time.Time
	dryRun     bool
	previewDir string
}

// weeklyModule est une annonce hebdomadaire independante des autres : une source en
// panne n'en retarde qu'une.
type weeklyModule struct {
	Key   string
	Label string
	Build func(*WeeklyBot, context.Context) (*Message, error)
}

var modules = []weeklyModule{
	{"circuit", "Circuit", func(b *WeeklyBot, ctx context.Context) (*Message, error) {
		c, err := b.fetchCircuit(ctx)
		if err != nil {
			return nil, err
		}
		return renderCircuit(c), nil
	}},
	{"calendar", "Calendrier 1999", func(b *WeeklyBot, ctx context.Context) (*Message, error) {
		c, err := b.fetchCalendar(ctx)
		if err != nil {
			return nil, err
		}
		return renderCalendar(c), nil
	}},
	{"acrithis", "Acrithis", func(b *WeeklyBot, ctx context.Context) (*Message, error) {
		a, err := b.fetchAcrithis(ctx)
		if err != nil {
			return nil, err
		}
		return renderAcrithis(a), nil
	}},
}

func main() {
	defer wflog.Init("weekly", wflog.Dir(), wflog.Retention()).Close()

	dryRun := flag.Bool("dry-run", false, "affiche les messages sans rien envoyer a Discord")
	once := flag.Bool("once", false, "un seul passage puis arret")
	preview := flag.String("preview", "", "avec -dry-run, dossier ou ecrire les images jointes")
	loots := flag.Bool("loots", false, "liste les cles utilisables dans loot_roles puis s'arrete")
	flag.Parse()
	if *loots {
		fmt.Println(strings.Join(allLoots(), "\n"))
		return
	}

	config, err := loadConfiguration(*dryRun)
	if err != nil {
		log.Fatalf("Failed to load configuration: %v", err)
	}

	bot := newBot(config)
	bot.dryRun = *dryRun
	bot.previewDir = *preview
	bot.loadState()

	log.Println("📅 Starting Weekly Bot...")
	if bot.dryRun {
		log.Println("🧪 Dry-run mode: no Discord message will be sent")
	}
	log.Printf("⚙️ Intervalle: %ds | deja annonce: %v", config.PollInterval, bot.seen)
	for _, mod := range modules {
		var names []string
		for _, t := range config.targets(mod.Key) {
			names = append(names, t.Name)
		}
		if len(names) == 0 {
			names = []string{"aucun salon, module ignore"}
		}
		log.Printf("📍 %s: %s", mod.Label, strings.Join(names, " + "))
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	bot.check(ctx)
	if *once {
		log.Println("🛑 Weekly Bot stopped (single run)")
		return
	}

	ticker := time.NewTicker(time.Duration(config.PollInterval) * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			log.Println("🛑 Weekly Bot stopped")
			return
		case <-ticker.C:
			bot.check(ctx)
		}
	}
}

func newBot(config *Config) *WeeklyBot {
	return &WeeklyBot{
		config:     config,
		httpClient: &http.Client{Timeout: 30 * time.Second},
		seen:       map[string]string{},
		lastError:  map[string]string{},
		now:        time.Now,
	}
}

func loadConfiguration(dryRun bool) (*Config, error) {
	loadEnvFile()

	config := &Config{PollInterval: 900}
	if interval := os.Getenv("WEEKLY_POLL_INTERVAL_SECONDS"); interval != "" {
		if i, err := strconv.Atoi(interval); err == nil && i > 0 {
			config.PollInterval = i
		}
	}

	if raw, err := os.ReadFile(configPath()); err == nil {
		var root struct {
			Weekly json.RawMessage `json:"weekly_config"`
		}
		if err := json.Unmarshal(raw, &root); err != nil {
			log.Printf("⚠️ config.json illisible: %v", err)
		} else if len(root.Weekly) > 0 {
			if err := json.Unmarshal(root.Weekly, config); err != nil {
				log.Printf("⚠️ weekly_config illisible: %v", err)
			}
		}
	}
	if config.WebhookURL == "" {
		config.WebhookURL = os.Getenv("WEEKLY_WEBHOOK_URL")
	}
	config.WebhookURL = usableWebhook(config.WebhookURL)

	// Pas de suffixe _WEBHOOK_URL : le watchdog diffuse ses incidents a toutes
	// les variables qui le portent.
	own := map[string]string{}
	hasTarget := config.WebhookURL != ""
	for _, mod := range modules {
		hook := config.ModuleWebhooks[mod.Key]
		if hook == "" {
			hook = os.Getenv("WEEKLY_" + strings.ToUpper(mod.Key) + "_WEBHOOK")
		}
		if hook = usableWebhook(hook); hook != "" {
			own[mod.Key] = hook
			hasTarget = true
		}
	}
	config.ModuleWebhooks = own

	config.checkRoles()

	if config.PollInterval <= 0 {
		return nil, fmt.Errorf("poll_interval must be > 0 seconds (got %d)", config.PollInterval)
	}
	if !dryRun && !hasTarget {
		return nil, errors.New("WEEKLY_WEBHOOK_URL or a WEEKLY_<MODULE>_WEBHOOK environment variable is required (or use -dry-run)")
	}
	return config, nil
}

// usableWebhook ecarte les valeurs d'exemple (YOUR_...).
func usableWebhook(hook string) string {
	if strings.Contains(hook, "YOUR_") {
		return ""
	}
	return hook
}

// target est un salon ou annoncer un module. Key identifie l'envoi dans l'etat :
// un salon en panne est retente seul, sans doublon dans l'autre.
type target struct {
	Key  string
	Name string
	URL  string
}

func (c *Config) targets(module string) []target {
	var out []target
	own := c.ModuleWebhooks[module]
	if own != "" {
		out = append(out, target{module + "@salon", "salon propre", own})
	}
	if c.WebhookURL != "" && c.WebhookURL != own && (own == "" || c.AlsoGeneral) {
		out = append(out, target{module, "salon general", c.WebhookURL})
	}
	return out
}

// check annonce chaque module une fois par semaine et par salon. Un module deja
// annonce partout ne declenche plus aucune requete avant le lundi suivant.
func (bot *WeeklyBot) check(ctx context.Context) {
	week := weekStart(bot.now()).Format("2006-01-02")
	for _, mod := range modules {
		targets := bot.config.targets(mod.Key)
		if bot.dryRun {
			targets = []target{{Key: mod.Key}}
		}
		pending := false
		for _, t := range targets {
			pending = pending || bot.seen[t.Key] != week
		}
		if !pending || ctx.Err() != nil {
			continue
		}

		message, err := mod.Build(bot, ctx)
		if err != nil {
			bot.report(mod, err)
			continue
		}

		var failures []error
		for i, t := range targets {
			if bot.seen[t.Key] == week {
				continue
			}
			// Le role n'est mentionne que dans le premier salon : deux copies ne
			// doivent pas notifier deux fois.
			if err := bot.send(ctx, mod, message, t.URL, i == 0); err != nil {
				failures = append(failures, fmt.Errorf("%s: %w", t.Name, err))
				continue
			}
			if bot.dryRun {
				continue
			}
			bot.seen[t.Key] = week
			if err := bot.saveState(); err != nil {
				log.Printf("⚠️ Etat hebdomadaire non enregistre: %v", err)
			}
			wflog.RecordDelivery(1)
			log.Printf("📬 %s annonce pour la semaine du %s (%s)", mod.Label, week, t.Name)
		}
		if err := errors.Join(failures...); err != nil {
			bot.report(mod, err)
			continue
		}
		delete(bot.lastError, mod.Key)
	}
}

// report logue une cause une seule fois : le wiki peut mettre des heures a
// etre complete, soit autant de passages identiques.
func (bot *WeeklyBot) report(mod weeklyModule, err error) {
	if bot.lastError[mod.Key] == err.Error() {
		return
	}
	bot.lastError[mod.Key] = err.Error()
	if errors.Is(err, errNotReady) {
		log.Printf("⏳ %s: %v, nouvel essai toutes les %ds", mod.Label, err, bot.config.PollInterval)
		return
	}
	log.Printf("❌ %s non annonce, il sera retente: %v", mod.Label, err)
}

func (bot *WeeklyBot) send(ctx context.Context, mod weeklyModule, message *Message, hook string, ping bool) error {
	payload := DiscordWebhook{
		Username:        "Weekly Bot",
		Flags:           flagComponentsV2,
		Components:      []Component{message.container()},
		AllowedMentions: AllowedMentions{Parse: []string{}},
	}
	if roles := bot.config.rolesFor(mod.Key, message.Loots); len(roles) > 0 && ping {
		mention := Component{Type: componentText, Content: "<@&" + strings.Join(roles, "> <@&") + ">"}
		payload.Components = append([]Component{mention}, payload.Components...)
		payload.AllowedMentions.Roles = roles
	}

	if bot.dryRun {
		text, _ := json.MarshalIndent(payload, "", "  ")
		log.Printf("🧪 Would send %s (%d images):\n%s", mod.Label, len(message.Files), text)
		if bot.previewDir != "" {
			for _, f := range message.Files {
				if err := os.WriteFile(filepath.Join(bot.previewDir, f.Name), f.Data, 0o644); err != nil {
					return err
				}
			}
		}
		return nil
	}

	body, contentType, err := encode(payload, message.Files)
	if err != nil {
		return err
	}
	return bot.post(ctx, hook, body, contentType)
}

// encode met le message et ses images dans un seul envoi multipart.
func encode(payload DiscordWebhook, files []Attachment) ([]byte, string, error) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return nil, "", err
	}
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	if err := form.WriteField("payload_json", string(raw)); err != nil {
		return nil, "", err
	}
	for i, f := range files {
		part, err := form.CreateFormFile(fmt.Sprintf("files[%d]", i), f.Name)
		if err != nil {
			return nil, "", err
		}
		if _, err := part.Write(f.Data); err != nil {
			return nil, "", err
		}
	}
	if err := form.Close(); err != nil {
		return nil, "", err
	}
	return body.Bytes(), form.FormDataContentType(), nil
}

func (bot *WeeklyBot) post(ctx context.Context, hook string, body []byte, contentType string) error {
	// Sans with_components, Discord ignore la mise en page d'un webhook.
	address, err := url.Parse(hook)
	if err != nil {
		return errors.New("URL du webhook invalide")
	}
	query := address.Query()
	query.Set("with_components", "true")
	address.RawQuery = query.Encode()

	for attempt := 1; ; attempt++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, address.String(), bytes.NewReader(body))
		if err != nil {
			return errors.New("URL du webhook invalide")
		}
		req.Header.Set("Content-Type", contentType)
		req.Header.Set("User-Agent", userAgent)

		resp, err := bot.httpClient.Do(req)
		if err != nil {
			// url.Error contient l'URL, donc le jeton du webhook : jamais dans
			// les journaux.
			var urlErr *url.Error
			if errors.As(err, &urlErr) {
				err = urlErr.Err
			}
			return err
		}
		status := resp.StatusCode
		retryAfter := parseRetryAfter(resp.Header.Get("Retry-After"))
		resp.Body.Close()

		if status == http.StatusTooManyRequests && attempt < webhookMaxAttempts {
			log.Printf("Discord rate limit (429), nouvelle tentative dans %s", retryAfter)
			time.Sleep(retryAfter)
			continue
		}
		if status < 200 || status >= 300 {
			return fmt.Errorf("webhook returned status %d", status)
		}
		return nil
	}
}

func (bot *WeeklyBot) loadState() {
	raw, err := os.ReadFile(stateFile)
	if err != nil {
		return
	}
	seen := map[string]string{}
	if err := json.Unmarshal(raw, &seen); err != nil || seen == nil {
		log.Printf("⚠️ %s illisible, la semaine en cours sera reannoncee", stateFile)
		return
	}
	bot.seen = seen
}

// saveState passe par un fichier temporaire : un arret brutal ne laisse pas de
// JSON tronque, qui ferait tout reannoncer.
func (bot *WeeklyBot) saveState() error {
	raw, err := json.Marshal(bot.seen)
	if err != nil {
		return err
	}
	tmp := stateFile + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, stateFile)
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
		if key, value, ok := strings.Cut(line, "="); ok {
			os.Setenv(strings.TrimSpace(key), strings.Trim(strings.TrimSpace(value), `"'`))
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

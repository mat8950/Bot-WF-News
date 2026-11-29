package main

import (
	"bufio"
	"bytes"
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

	// ShardRotation : eclat hebdomadaire de Bird 3, calcule faute de source.
	ShardRotation ShardRotation `json:"shard_rotation"`
}

type PingRoles struct {
	General string `json:"general"`
}

type ResetBot struct {
	config     *Config
	httpClient *http.Client
	lastPeriod string // the week already announced: one digest per reset
	dryRun     bool
}

func main() {
	// Journal structure sur disque, en plus du flux systemd. Installe en
	// premier: tout ce qui suit doit y etre capture.
	defer wflog.Init("reset", wflog.Dir(), wflog.Retention()).Close()

	dryRun := flag.Bool("dry-run", false, "log what would be posted without sending to Discord")
	once := flag.Bool("once", false, "run a single check then exit")
	force := flag.Bool("force", false, "post even if this week was already announced, for testing")
	flag.Parse()

	config, err := loadConfiguration(*dryRun)
	if err != nil {
		log.Fatalf("Failed to load configuration: %v", err)
	}

	bot := &ResetBot{
		config:     config,
		httpClient: &http.Client{Timeout: 30 * time.Second},
		dryRun:     *dryRun,
	}

	bot.loadSeenData()
	if *force {
		bot.lastPeriod = ""
		log.Println("⏩ Force: la semaine deja annoncee sera repostee")
	}

	log.Println("🗓️ Starting Reset Bot...")
	if bot.dryRun {
		log.Println("🧪 Dry-run mode: no Discord message will be sent")
	}
	log.Printf("⚙️ Intervalle: %ds | derniere semaine annoncee: %q", config.PollInterval, bot.lastPeriod)

	if config.PingRoles.General == "" {
		log.Println("⚠️ Aucun role dans ping_roles.general: le digest partira sans mention")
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
		bot.checkReset(ctx)
		log.Println("🛑 Reset Bot stopped (single run)")
		return
	}

	bot.run(ctx)
	log.Println("🛑 Reset Bot stopped")
}

func loadConfiguration(dryRun bool) (*Config, error) {
	loadEnvFile()

	config := &Config{
		// The reset lands Monday 00:00 UTC; a quarter-hour granularity is
		// plenty and keeps the API load negligible.
		PollInterval: 900,
	}

	envWebhook := os.Getenv("RESET_WEBHOOK_URL")

	if interval := os.Getenv("RESET_POLL_INTERVAL_SECONDS"); interval != "" {
		if i, err := strconv.Atoi(interval); err == nil && i > 0 {
			config.PollInterval = i
		}
	}

	// Decoded straight onto the defaults: an absent key keeps its default.
	if raw, err := os.ReadFile(configPath()); err == nil {
		var mainConfig struct {
			ResetConfig json.RawMessage `json:"reset_config"`
		}
		if err := json.Unmarshal(raw, &mainConfig); err != nil {
			log.Printf("Warning: Failed to parse config.json: %v", err)
		} else if len(mainConfig.ResetConfig) > 0 {
			if err := json.Unmarshal(mainConfig.ResetConfig, config); err != nil {
				log.Printf("Warning: Failed to parse reset_config: %v", err)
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
		return nil, fmt.Errorf("RESET_WEBHOOK_URL environment variable is required (or use -dry-run)")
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

func (bot *ResetBot) run(ctx context.Context) {
	ticker := time.NewTicker(time.Duration(bot.config.PollInterval) * time.Second)
	defer ticker.Stop()

	bot.checkReset(ctx)

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			bot.checkReset(ctx)
		}
	}
}

// checkReset posts one digest per week. The trigger is the week *changing*,
// not a clock match: that survives restarts, timezone confusion, and the API
// publishing the new week a few minutes late.
func (bot *ResetBot) checkReset(ctx context.Context) {
	snapshot := bot.fetchSnapshot(ctx)

	period := snapshot.periodKey()
	if period == "" {
		log.Printf("⚠️ Semaine indeterminable (sources en echec: %s)", strings.Join(snapshot.Failed, ", "))
		return
	}

	if period == bot.lastPeriod {
		return
	}

	log.Printf("🔍 Nouvelle semaine detectee: %s (sources en echec: %d)", period, len(snapshot.Failed))

	// Only record the week once the digest actually reached Discord.
	if err := bot.sendDigest(snapshot); err != nil {
		log.Printf("❌ Digest non livre, il sera retente: %v", err)
		return
	}

	bot.lastPeriod = period
	bot.saveSeenData()
}

func (bot *ResetBot) sendDigest(snapshot *WeeklySnapshot) error {
	embed := bot.buildDigest(snapshot)

	content := ""
	if role := bot.config.PingRoles.General; role != "" {
		content = fmt.Sprintf("<@&%s>", role)
	}

	webhook := DiscordWebhook{
		Content:   content,
		Username:  "Reset Bot",
		AvatarURL: teshinIcon,
		Embeds:    []DiscordEmbed{embed},
	}

	if bot.dryRun {
		payload, _ := json.MarshalIndent(webhook, "", "  ")
		log.Printf("🧪 Would send:\n%s", payload)
		return nil
	}

	if err := bot.sendDiscordWebhook(bot.config.WebhookURL, webhook); err != nil {
		return err
	}

	wflog.RecordDelivery(1)
	log.Println("📬 Sent weekly reset digest")
	return nil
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
	LastPeriod string `json:"last_period"`
}

func (bot *ResetBot) loadSeenData() {
	file, err := os.Open("seen_reset.json")
	if err != nil {
		return
	}
	defer file.Close()

	var state seenState
	if err := json.NewDecoder(file).Decode(&state); err != nil {
		log.Println("Warning: Failed to load last announced week")
		return
	}
	bot.lastPeriod = state.LastPeriod
}

// saveSeenData records only the week just announced: a single value that
// cannot grow, unlike a map of every week ever seen.
func (bot *ResetBot) saveSeenData() {
	if bot.dryRun {
		return // un test a blanc ne doit rien persister
	}

	if file, err := os.Create("seen_reset.json"); err == nil {
		defer file.Close()
		if err := json.NewEncoder(file).Encode(seenState{LastPeriod: bot.lastPeriod}); err != nil {
			log.Printf("Warning: failed to persist dedup state: %v", err)
		}
	}
}

func (bot *ResetBot) sendDiscordWebhook(webhookURL string, payload DiscordWebhook) error {
	jsonData, err := json.Marshal(payload)
	if err != nil {
		return err
	}

	// A 429 is retried while honouring Retry-After: a rate-limited burst is
	// delayed rather than reported as a failure and dropped.
	for attempt := 1; ; attempt++ {
		req, err := http.NewRequest("POST", webhookURL, bytes.NewReader(jsonData))
		if err != nil {
			return err
		}

		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("User-Agent", "Warframe-Reset-Bot/1.0")

		resp, err := bot.httpClient.Do(req)
		if err != nil {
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

// configPath returns the shared config.json handed down by the orchestrator via
// WF_CONFIG_PATH, or the local file when the bot is run standalone.
func configPath() string {
	if path := os.Getenv("WF_CONFIG_PATH"); path != "" {
		return path
	}
	return "config.json"
}

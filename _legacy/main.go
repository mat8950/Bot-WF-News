package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

func main() {
	config, err := loadConfiguration()
	if err != nil {
		log.Fatalf("Failed to load configuration: %v", err)
	}

	bot := &WarframeBot{
		config:        config,
		httpClient:    &http.Client{Timeout: 30 * time.Second},
		seenInvasions: make(map[string]bool),
		seenHotfixes:  make(map[string]bool),
		lastArchonDay: 0,
		logger:        NewLogger(10),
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

	bot.displayStatus()
	bot.logger.Log("🚀 Starting Warframe News Bot...")

	bot.run(ctx)
	bot.logger.Log("🛑 Bot stopped")
}

type Config struct {
	ArchonHuntWebhookURL string            `json:"archon_hunt_webhook_url"`
	HotfixWebhookURL     string            `json:"hotfix_webhook_url"`
	InvasionWebhookURL   string            `json:"invasion_webhook_url"`
	PollInterval         int               `json:"poll_interval"`
	InvasionWebhooks     map[string]string `json:"invasion_webhooks"` // role -> webhook URL
	InvasionRoles        map[string]string `json:"invasion_roles"`    // reward -> role ID
}

type WarframeBot struct {
	config        *Config
	httpClient    *http.Client
	seenInvasions map[string]bool
	seenHotfixes  map[string]bool
	lastArchonDay int // day of year for last archon notification
	logger        *Logger
}

type Logger struct {
	lines    []string
	maxLines int
	mu       sync.Mutex
}

func loadConfiguration() (*Config, error) {
	loadEnvFile()

	config := &Config{
		PollInterval:     300, // default 5 minutes
		InvasionWebhooks: make(map[string]string),
		InvasionRoles:    make(map[string]string),
	}

	config.ArchonHuntWebhookURL = os.Getenv("ARCHON_HUNT_WEBHOOK_URL")
	config.HotfixWebhookURL = os.Getenv("HOTFIX_WEBHOOK_URL")
	config.InvasionWebhookURL = os.Getenv("INVASION_WEBHOOK_URL")

	if config.ArchonHuntWebhookURL == "" {
		return nil, fmt.Errorf("ARCHON_HUNT_WEBHOOK_URL environment variable is required")
	}
	if config.HotfixWebhookURL == "" {
		return nil, fmt.Errorf("HOTFIX_WEBHOOK_URL environment variable is required")
	}
	if config.InvasionWebhookURL == "" {
		return nil, fmt.Errorf("INVASION_WEBHOOK_URL environment variable is required")
	}

	if interval := os.Getenv("POLL_INTERVAL_SECONDS"); interval != "" {
		if i, err := strconv.Atoi(interval); err == nil && i > 0 {
			config.PollInterval = i
		}
	}

	if file, err := os.Open("config.json"); err == nil {
		defer file.Close()
		if err := json.NewDecoder(file).Decode(config); err != nil {
			log.Printf("Warning: Failed to parse config.json: %v", err)
		}
	}

	return config, nil
}

func (bot *WarframeBot) run(ctx context.Context) {
	ticker := time.NewTicker(time.Duration(bot.config.PollInterval) * time.Second)
	defer ticker.Stop()

	displayTicker := time.NewTicker(5 * time.Second)
	defer displayTicker.Stop()

	bot.checkAll(ctx)

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			bot.checkAll(ctx)
		case <-displayTicker.C:
			bot.displayStatus()
		}
	}
}

func loadEnvFile() {
	file, err := os.Open(".env")
	if err != nil {
		return
	}
	defer file.Close()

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

func NewLogger(maxLines int) *Logger {
	return &Logger{
		lines:    make([]string, 0, maxLines),
		maxLines: maxLines,
	}
}

func (l *Logger) Log(msg string) {
	l.mu.Lock()
	defer l.mu.Unlock()

	timestamp := time.Now().Format("2006/01/02 15:04:05")
	line := fmt.Sprintf("%s %s", timestamp, msg)

	l.lines = append(l.lines, line)

	if len(l.lines) > l.maxLines {
		l.lines = l.lines[len(l.lines)-l.maxLines:]
	}

	fmt.Println(line)
}

func (l *Logger) Clear() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.lines = make([]string, 0, l.maxLines)
}

func (l *Logger) GetLines() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	result := make([]string, len(l.lines))
	copy(result, l.lines)
	return result
}

func clearTerminal() {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		cmd = exec.Command("cmd", "/c", "cls")
	default:
		cmd = exec.Command("clear")
	}
	cmd.Stdout = os.Stdout
	cmd.Run()
}

func (bot *WarframeBot) displayStatus() {
	clearTerminal()

	fmt.Println("📰 ===============================================")
	fmt.Println("🚀 WARFRAME NEWS MONITOR BOT")
	fmt.Println("===============================================")
	fmt.Printf("⚙️  Poll Interval: %d seconds\n", bot.config.PollInterval)
	fmt.Printf("💾 Seen Invasions: %d\n", len(bot.seenInvasions))
	fmt.Printf("💾 Seen Hotfixes: %d\n", len(bot.seenHotfixes))
	fmt.Printf("📅 Last Archon Day: %d\n", bot.lastArchonDay)
	fmt.Printf("🕒 Current Time: %s\n", time.Now().Format("2006/01/02 15:04:05"))
	fmt.Println("===============================================")

	lines := bot.logger.GetLines()
	if len(lines) > 0 {
		fmt.Println("📋 RECENT ACTIVITY:")
		for _, line := range lines {
			fmt.Println(line)
		}
		fmt.Println("===============================================")
	}

	fmt.Println("ℹ️  Press Ctrl+C to stop the bot")
	fmt.Println()
}

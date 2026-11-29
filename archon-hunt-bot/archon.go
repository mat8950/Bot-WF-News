package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"

	worldstate "warframe-worldstate"

	wflog "warframe-log"
)

// Archon Hunt structures
type ArchonHunt struct {
	ID          string    `json:"id"`
	Activation  string    `json:"activation"`
	Expiry      string    `json:"expiry"`
	StartString string    `json:"startString"`
	Active      bool      `json:"active"`
	Boss        string    `json:"boss"`
	Missions    []Mission `json:"missions"`
	Rewards     []string  `json:"rewards"`
}

// IsActive replaces the API's "active" field, which the public endpoint no
// longer returns — Go decoded it as false and the bot could never post.
func (a *ArchonHunt) IsActive(now time.Time) bool {
	activation, errActivation := time.Parse(time.RFC3339, a.Activation)
	expiry, errExpiry := time.Parse(time.RFC3339, a.Expiry)
	if errActivation != nil || errExpiry != nil {
		return false
	}
	return !now.Before(activation) && now.Before(expiry)
}

// BossName strips the "Archon " prefix the API now prepends, so role keys,
// avatars and shards keep matching ("Archon Amar" -> "Amar").
func (a *ArchonHunt) BossName() string {
	return strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(a.Boss), "Archon"))
}

type Mission struct {
	Node             string `json:"node"`
	NodeKey          string `json:"nodeKey"`
	Type             string `json:"type"`
	TypeKey          string `json:"typeKey"`
	Nightmare        bool   `json:"nightmare"`
	ArchwingRequired bool   `json:"archwingRequired"`
}

type DiscordWebhook struct {
	Content   string         `json:"content,omitempty"`
	Username  string         `json:"username,omitempty"`
	AvatarURL string         `json:"avatar_url,omitempty"`
	Embeds    []DiscordEmbed `json:"embeds,omitempty"`
}

type DiscordEmbed struct {
	Author      *DiscordEmbedAuthor `json:"author,omitempty"`
	Title       string              `json:"title,omitempty"`
	Description string              `json:"description,omitempty"`
	URL         string              `json:"url,omitempty"`
	Color       int                 `json:"color,omitempty"`
	Image       *DiscordEmbedImage  `json:"image,omitempty"`
	Thumbnail   *DiscordEmbedImage  `json:"thumbnail,omitempty"`
	Footer      *DiscordEmbedFooter `json:"footer,omitempty"`
	Timestamp   string              `json:"timestamp,omitempty"`
	Fields      []DiscordEmbedField `json:"fields,omitempty"`
}

// DiscordEmbedAuthor renders the small header line above the title.
type DiscordEmbedAuthor struct {
	Name    string `json:"name"`
	IconURL string `json:"icon_url,omitempty"`
}

type DiscordEmbedImage struct {
	URL string `json:"url"`
}

type DiscordEmbedFooter struct {
	Text    string `json:"text"`
	IconURL string `json:"icon_url,omitempty"`
}

type DiscordEmbedField struct {
	Name   string `json:"name"`
	Value  string `json:"value"`
	Inline bool   `json:"inline"`
}

// fetchArchonHunt passe par le module partage: warframestat tant qu il est frais,
// worldstate de Digital Extremes des qu il decroche.
func (bot *ArchonHuntBot) fetchArchonHunt(ctx context.Context) (*ArchonHunt, error) {
	var out ArchonHunt
	if err := wsFetch(ctx, worldstate.KindArchonHunt, "https://api.warframestat.us/pc/archonHunt/", &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (bot *ArchonHuntBot) sendArchonHuntNotification(archonHunt *ArchonHunt) error {
	embed := bot.createArchonHuntEmbed(archonHunt)
	boss := archonHunt.BossName()
	avatarURL := bot.getArchonAvatarURL(boss)

	// Get role for this archon boss
	content := ""
	if roleID, exists := bot.config.ArchonRoles["archon_general"]; exists && roleID != "" {
		content = fmt.Sprintf("<@&%s>", roleID)
	}
	// Check for boss-specific role
	bossKey := fmt.Sprintf("archon_%s", strings.ToLower(boss))
	if roleID, exists := bot.config.ArchonRoles[bossKey]; exists && roleID != "" {
		if content != "" {
			content += " "
		}
		content += fmt.Sprintf("<@&%s>", roleID)
	}

	webhook := DiscordWebhook{
		Content:   content,
		Username:  "Archon Hunt Bot",
		AvatarURL: avatarURL,
		Embeds:    []DiscordEmbed{embed},
	}

	if bot.dryRun {
		payload, _ := json.MarshalIndent(webhook, "", "  ")
		fmt.Printf("🧪 Would send:\n%s\n", payload)
		return nil
	}

	if err := bot.sendDiscordWebhook(bot.config.WebhookURL, webhook); err != nil {
		return err
	}

	wflog.RecordDelivery(1)
	fmt.Println("📬 Sent Archon Hunt notification")
	return nil
}

func (bot *ArchonHuntBot) createArchonHuntEmbed(archonHunt *ArchonHunt) DiscordEmbed {
	boss := archonHunt.BossName()
	crystal, crystalImage := bot.getArchonCrystal(boss)

	expiryTime, _ := time.Parse(time.RFC3339, archonHunt.Expiry)
	timestamp := fmt.Sprintf("<t:%d:R>", expiryTime.Unix())

	missions := make([]string, 0, len(archonHunt.Missions))
	for i, mission := range archonHunt.Missions {
		missionType := mission.Type
		if mission.Nightmare {
			missionType += " · Cauchemar"
		}
		if mission.ArchwingRequired {
			missionType += " · Archwing"
		}
		missions = append(missions, fmt.Sprintf("`%d` **%s** — %s", i+1, mission.Node, missionType))
	}

	return DiscordEmbed{
		Author: &DiscordEmbedAuthor{
			Name:    "Chasse à l'Archonte · récap hebdomadaire",
			IconURL: crystalImage,
		},
		Title: fmt.Sprintf("Archonte %s", boss),
		Description: fmt.Sprintf("%s\nExpire %s\n\n**Missions**\n%s",
			crystal, timestamp, strings.Join(missions, "\n")),
		Color:     0xB8860B,
		Thumbnail: &DiscordEmbedImage{URL: crystalImage},
		Footer:    &DiscordEmbedFooter{Text: "Warframe · Chasse à l'Archonte"},
		Timestamp: time.Now().Format(time.RFC3339),
	}
}

// All wiki URLs below were resolved through the Fandom API and checked to
// return 200 — the previous hardcoded paths were all 404.
func (bot *ArchonHuntBot) getArchonAvatarURL(boss string) string {
	avatars := map[string]string{
		"Boreal": "https://static.wikia.nocookie.net/warframe/images/1/1c/ArchonBoreal.png",
		"Nira":   "https://static.wikia.nocookie.net/warframe/images/4/4c/ArchonNira.png",
		"Amar":   "https://static.wikia.nocookie.net/warframe/images/b/be/ArchonAmar.png",
	}

	if url, exists := avatars[boss]; exists {
		return url
	}
	return archonShardFallback
}

const archonShardFallback = "https://static.wikia.nocookie.net/warframe/images/1/14/ArchonShard.png"

// getArchonCrystal returns the Archon Shard dropped by the given boss.
func (bot *ArchonHuntBot) getArchonCrystal(boss string) (string, string) {
	shards := map[string]struct {
		name  string
		image string
	}{
		"Boreal": {"Éclat d'Archonte Azur", "https://static.wikia.nocookie.net/warframe/images/9/93/AzureArchonShard.png"},
		"Nira":   {"Éclat d'Archonte Ambre", "https://static.wikia.nocookie.net/warframe/images/d/de/AmberArchonShard.png"},
		"Amar":   {"Éclat d'Archonte Cramoisi", "https://static.wikia.nocookie.net/warframe/images/0/0e/CrimsonArchonShard.png"},
	}

	if shard, exists := shards[boss]; exists {
		return shard.name, shard.image
	}
	return "Éclat inconnu", archonShardFallback
}

func (bot *ArchonHuntBot) sendDiscordWebhook(webhookURL string, payload DiscordWebhook) error {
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
		req.Header.Set("User-Agent", "Warframe-ArchonHunt-Bot/1.0")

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

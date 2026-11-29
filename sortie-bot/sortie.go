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

const (
	sortieURL = "https://api.warframestat.us/pc/sortie"

	// Resolved through the Fandom API and checked to return 200. Never hardcode
	// a wiki path from memory: a dead image is silent in the logs.
	sortieIcon = "https://static.wikia.nocookie.net/warframe/images/b/b2/Sortie.png"
)

// factionIcons only holds icons verified to return 200. Anything else (notably
// Corrupted, which has no faction icon on the wiki) falls back to sortieIcon.
var factionIcons = map[string]string{
	"Grineer":  "https://static.wikia.nocookie.net/warframe/images/6/64/Grineer.png",
	"Corpus":   "https://static.wikia.nocookie.net/warframe/images/0/05/Corpus.png",
	"Infested": "https://static.wikia.nocookie.net/warframe/images/c/c4/Infested.png",
}

// Sortie mirrors SortieDto from the WarframeStatus OpenAPI spec
// (docs.warframestat.us/openapi.json). Note that "missions" comes back empty
// and the real content lives in "variants".
type Sortie struct {
	ID         string          `json:"id"`
	Activation string          `json:"activation"`
	Expiry     string          `json:"expiry"`
	Boss       string          `json:"boss"`
	Faction    string          `json:"faction"`
	FactionKey string          `json:"factionKey"`
	RewardPool string          `json:"rewardPool"`
	Variants   []SortieVariant `json:"variants"`
}

// SortieVariant mirrors SortieVariantDto.
type SortieVariant struct {
	MissionType         string `json:"missionType"`
	MissionTypeKey      string `json:"missionTypeKey"`
	Modifier            string `json:"modifier"`
	ModifierDescription string `json:"modifierDescription"`
	Node                string `json:"node"`
	NodeKey             string `json:"nodeKey"`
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

// fetchSortie passe par le module partage: warframestat tant qu il est frais,
// worldstate de Digital Extremes des qu il decroche.
func (bot *SortieBot) fetchSortie(ctx context.Context) (*Sortie, error) {
	var out Sortie
	if err := wsFetch(ctx, worldstate.KindSortie, sortieURL, &out); err != nil {
		return nil, err
	}
	out.Faction = canonicalFaction(out.Faction)
	return &out, nil
}

// canonicalFaction ramene la faction publiee par l'API au vocabulaire de la
// configuration. Les deux sources (warframestat et le repli, qui partagent la
// table sortieData de WFCD) publient « Infestation », alors que
// ping_roles.factions, les icones et les couleurs sont ecrits en « Infested » :
// une sortie infestee ne recevait ni son role, ni son icone, ni sa couleur.
// Constate sur /pc/sortie le 2026-11-29 (boss Lephantis).
func canonicalFaction(faction string) string {
	if strings.EqualFold(faction, "Infestation") {
		return "Infested"
	}
	return faction
}

func (bot *SortieBot) sendSortieNotification(sortie *Sortie) error {
	embed := bot.createSortieEmbed(sortie)
	content := strings.Join(bot.collectRolePings(sortie), " ")

	webhook := DiscordWebhook{
		Content:   content,
		Username:  "Sortie Bot",
		AvatarURL: sortieIcon,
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
	log.Println("📬 Sent sortie notification")
	return nil
}

// collectRolePings gathers the applicable role mentions, without duplicates.
func (bot *SortieBot) collectRolePings(sortie *Sortie) []string {
	var pings []string
	seen := make(map[string]bool)

	add := func(roleID string) {
		if roleID == "" || seen[roleID] {
			return
		}
		pings = append(pings, fmt.Sprintf("<@&%s>", roleID))
		seen[roleID] = true
	}

	add(bot.config.PingRoles.General)
	add(bot.config.PingRoles.Factions[sortie.Faction])

	return pings
}

func (bot *SortieBot) createSortieEmbed(sortie *Sortie) DiscordEmbed {
	expiry, err := time.Parse(time.RFC3339, sortie.Expiry)

	boss := sortie.Boss
	if boss == "" {
		boss = "Sortie du jour"
	}

	header := "Sortie du jour"
	if sortie.Faction != "" {
		header += " · " + sortie.Faction
	}

	thumbnail := sortieIcon
	if icon, ok := factionIcons[sortie.Faction]; ok {
		thumbnail = icon
	}

	var description strings.Builder
	if err == nil {
		fmt.Fprintf(&description, "Se termine <t:%d:R> · <t:%d:t>\n\n", expiry.Unix(), expiry.Unix())
	}

	for i, variant := range sortie.Variants {
		fmt.Fprintf(&description, "`%d` **%s** — %s\n", i+1, variant.Node, variant.MissionType)
		if variant.Modifier != "" {
			fmt.Fprintf(&description, "%s\n", variant.Modifier)
		}
		if i < len(sortie.Variants)-1 {
			description.WriteString("\n")
		}
	}

	return DiscordEmbed{
		Author:      &DiscordEmbedAuthor{Name: header, IconURL: sortieIcon},
		Title:       boss,
		Description: description.String(),
		Color:       factionColor(sortie.Faction),
		Thumbnail:   &DiscordEmbedImage{URL: thumbnail},
		Footer:      &DiscordEmbedFooter{Text: "Warframe · Sortie"},
		Timestamp:   time.Now().Format(time.RFC3339),
	}
}

func factionColor(faction string) int {
	switch faction {
	case "Grineer":
		return 0xA8442A
	case "Corpus":
		return 0x3A7CA5
	case "Infested":
		return 0x7EA04D
	case "Corrupted":
		return 0xC9A227
	default:
		return 0x8E44AD
	}
}

func (bot *SortieBot) sendDiscordWebhook(webhookURL string, payload DiscordWebhook) error {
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
		req.Header.Set("User-Agent", "Warframe-Sortie-Bot/1.0")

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

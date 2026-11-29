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
)

// The previous Update.png thumb/64px- variant was a 404 and no Update.png
// exists on the wiki any more; Lotus is the in-game source of transmissions,
// so it stands in. Resolved through the Fandom API, checked to return 200.
const hotfixIcon = "https://static.wikia.nocookie.net/warframe/images/4/47/Lotus.png"

// News structures for hotfixes
type NewsItem struct {
	ID           string       `json:"id"`
	Message      string       `json:"message"`
	Link         string       `json:"link"`
	ImageLink    string       `json:"imageLink"`
	Priority     bool         `json:"priority"`
	Date         string       `json:"date"`
	Eta          string       `json:"eta"`
	Update       bool         `json:"update"`
	PrimeAccess  bool         `json:"primeAccess"`
	Stream       bool         `json:"stream"`
	Translations Translations `json:"translations"`
}

type Translations struct {
	En string `json:"en"`
	Fr string `json:"fr"`
	Es string `json:"es"`
	De string `json:"de"`
	It string `json:"it"`
	Ko string `json:"ko"`
	Pl string `json:"pl"`
	Pt string `json:"pt"`
	Ru string `json:"ru"`
	Tr string `json:"tr"`
	Ja string `json:"ja"`
	Zh string `json:"zh"`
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

// fetchNews passe par le module partage: warframestat tant qu il est frais,
// worldstate de Digital Extremes des qu il decroche.
func (bot *HotfixBot) fetchNews(ctx context.Context) ([]NewsItem, error) {
	var out []NewsItem
	if err := wsFetch(ctx, worldstate.KindNews, "https://api.warframestat.us/pc/news/", &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (bot *HotfixBot) filterNewHotfixes(news []NewsItem) []NewsItem {
	var newHotfixes []NewsItem

	for _, item := range news {
		if bot.seenHotfixes.Has(item.ID) {
			continue
		}

		// Check if it's a hotfix
		if strings.Contains(strings.ToLower(item.Message), "hotfix") ||
			strings.Contains(strings.ToLower(item.Message), "hot fix") {
			newHotfixes = append(newHotfixes, item)
		}
	}

	return newHotfixes
}

func (bot *HotfixBot) sendHotfixNotification(hotfix *NewsItem) error {
	embed := bot.createHotfixEmbed(hotfix)

	// Get role for hotfix notifications
	content := ""
	if roleID, exists := bot.config.HotfixRoles["hotfix_general"]; exists && roleID != "" {
		content = fmt.Sprintf("<@&%s>", roleID)
	}

	webhook := DiscordWebhook{
		Content:   content,
		Username:  "Hotfix Bot",
		AvatarURL: hotfixIcon,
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

	fmt.Println("📬 Sent hotfix notification")
	return nil
}

func (bot *HotfixBot) createHotfixEmbed(hotfix *NewsItem) DiscordEmbed {
	dateTime, _ := time.Parse(time.RFC3339, hotfix.Date)

	embed := DiscordEmbed{
		Author: &DiscordEmbedAuthor{
			Name:    "Warframe · Hotfix",
			IconURL: hotfixIcon,
		},
		Title:       hotfix.Message,
		Description: fmt.Sprintf("Publié <t:%d:R>\n[Lire les notes de version](%s)", dateTime.Unix(), hotfix.Link),
		URL:         hotfix.Link,
		Color:       0xC0392B,
		Footer: &DiscordEmbedFooter{
			Text: "Warframe · Hotfix",
		},
		Timestamp: dateTime.Format(time.RFC3339),
	}

	if hotfix.ImageLink != "" {
		embed.Image = &DiscordEmbedImage{
			URL: hotfix.ImageLink,
		}
	}

	return embed
}

func (bot *HotfixBot) sendDiscordWebhook(webhookURL string, payload DiscordWebhook) error {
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
		req.Header.Set("User-Agent", "Warframe-Hotfix-Bot/1.0")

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

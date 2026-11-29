package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"sort"
	"strings"
	"time"

	worldstate "warframe-worldstate"

	wflog "warframe-log"
)

const (
	voidTraderURL = "https://api.warframestat.us/pc/voidTrader"

	// Resolved through the Fandom API (allimages search, not guessed) and each
	// checked to return 200. Never hardcode a wiki path from memory: six of them
	// were already 404 in this project, and a dead image is silent in the logs.
	baroIcon   = "https://static.wikia.nocookie.net/warframe/images/1/1e/BaroEmoji.png"
	ducatsIcon = "https://static.wikia.nocookie.net/warframe/images/d/d5/OrokinDucats.png"

	// Discord caps a description at 4096 characters; stay well under it.
	maxInventoryLines = 40
)

// VoidTrader mirrors VoidTraderDto from the WarframeStatus OpenAPI spec
// (docs.warframestat.us/openapi.json). Field names come from the spec, not
// from guesswork: inventory is empty until Baro actually arrives.
type VoidTrader struct {
	ID           string           `json:"id"`
	Activation   string           `json:"activation"`
	Expiry       string           `json:"expiry"`
	Character    string           `json:"character"`
	Location     string           `json:"location"`
	Completed    bool             `json:"completed"`
	Inventory    []VoidTraderItem `json:"inventory"`
	Schedule     []VoidTraderSlot `json:"schedule"`
	InitialStart string           `json:"initialStart"`
}

// VoidTraderItem mirrors VoidTraderItemDto.
type VoidTraderItem struct {
	Item       string  `json:"item"`
	Ducats     float64 `json:"ducats"`
	Credits    float64 `json:"credits"`
	UniqueName string  `json:"uniqueName"`
}

// VoidTraderSlot mirrors VoidTraderScheduleDto.
type VoidTraderSlot struct {
	Item   string `json:"item"`
	Expiry string `json:"expiry"`
}

// Notification is the single message an event may produce.
type Notification struct {
	Kind   string // "advance" or "arrival"
	Visit  string // identifies one visit, see visitKey
	Key    string // dedup key, one event fires once
	Trader *VoidTrader
	Start  time.Time
	End    time.Time
}

// visitKey identifies ONE visit of Baro.
//
// The trader id alone is not enough: it never changes. Both sources publish
// "5d1e07a0a38e4a4fdd7cefca" for every visit (checked on 2026-11-29: same id
// for the Nov 27 visit and the Dec 11 one). Keyed on the id, the first visit
// announced on 2026-08-21 marked every later one as already seen, and the bot
// stayed silent for three months without a single error line.
//
// The arrival date is what tells two visits apart. It is taken from the parsed
// time, not the raw string, so warframestat and the Digital Extremes fallback
// produce the same key for the same visit.
func visitKey(traderID string, start time.Time) string {
	return fmt.Sprintf("%s@%d", traderID, start.Unix())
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

// fetchVoidTrader passe par le module partage: warframestat tant qu il est frais,
// worldstate de Digital Extremes des qu il decroche.
func (bot *VoidTraderBot) fetchVoidTrader(ctx context.Context) (*VoidTrader, error) {
	var out VoidTrader
	if err := wsFetch(ctx, worldstate.KindVoidTrader, voidTraderURL, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// decideNotification returns the single message this visit should produce, or
// nil. Two events per visit at most: one heads-up, one on arrival.
func (bot *VoidTraderBot) decideNotification(trader *VoidTrader, now time.Time) *Notification {
	if trader == nil || trader.ID == "" {
		return nil
	}

	start, errStart := time.Parse(time.RFC3339, trader.Activation)
	end, errEnd := time.Parse(time.RFC3339, trader.Expiry)
	if errStart != nil || errEnd != nil {
		log.Printf("⚠️ Dates illisibles (activation=%q expiry=%q)", trader.Activation, trader.Expiry)
		return nil
	}

	// Already gone.
	if !now.Before(end) {
		return nil
	}

	visit := visitKey(trader.ID, start)

	// He is here: the inventory is populated only during the visit.
	if !now.Before(start) {
		if !bot.config.NotifyOnArrival {
			return nil
		}
		return &Notification{
			Kind:   "arrival",
			Visit:  visit,
			Key:    visit + "-arrival",
			Trader: trader,
			Start:  start,
			End:    end,
		}
	}

	// Still to come: heads-up once inside the notice window.
	if bot.config.AdvanceNoticeHours > 0 {
		window := time.Duration(bot.config.AdvanceNoticeHours) * time.Hour
		if start.Sub(now) <= window {
			return &Notification{
				Kind:   "advance",
				Visit:  visit,
				Key:    visit + "-advance",
				Trader: trader,
				Start:  start,
				End:    end,
			}
		}
	}

	return nil
}

// forgetOtherVisits keeps only the events of the given visit. One visit runs
// at a time, so the dedup state stays at two keys at most instead of growing
// forever — and the keys of the old id-only format are dropped on the way.
func (bot *VoidTraderBot) forgetOtherVisits(visit string) {
	for key := range bot.seenEvents {
		if !strings.HasPrefix(key, visit+"-") {
			delete(bot.seenEvents, key)
		}
	}
}

func (bot *VoidTraderBot) sendNotification(notification *Notification) error {
	embed := bot.createEmbed(notification)

	content := ""
	if role := bot.config.PingRoles.General; role != "" {
		content = fmt.Sprintf("<@&%s>", role)
	}

	webhook := DiscordWebhook{
		Content:   content,
		Username:  "Void Trader Bot",
		AvatarURL: baroIcon,
		Embeds:    []DiscordEmbed{embed},
	}

	if bot.dryRun {
		payload, _ := json.MarshalIndent(webhook, "", "  ")
		log.Printf("🧪 Would send (%s):\n%s", notification.Kind, payload)
		return nil
	}

	if err := bot.sendDiscordWebhook(bot.config.WebhookURL, webhook); err != nil {
		return err
	}

	wflog.RecordDelivery(1)
	log.Printf("📬 Sent void trader notification (%s)", notification.Kind)
	return nil
}

func (bot *VoidTraderBot) createEmbed(notification *Notification) DiscordEmbed {
	trader := notification.Trader

	character := trader.Character
	if character == "" {
		character = "Void Trader"
	}

	location := trader.Location
	if location == "" {
		location = "Relais inconnu"
	}

	var header string
	var description strings.Builder

	if notification.Kind == "advance" {
		header = character + " · arrive bientôt"
		fmt.Fprintf(&description, "Arrive <t:%d:R> · <t:%d:F>\nRepart <t:%d:R>",
			notification.Start.Unix(), notification.Start.Unix(), notification.End.Unix())

		// The schedule lists upcoming visits when the API exposes them.
		if preview := formatSchedule(trader.Schedule); preview != "" {
			fmt.Fprintf(&description, "\n\n**Prochaines visites**\n%s", preview)
		}
		description.WriteString("\n\n_L'inventaire n'est publié qu'à son arrivée._")
	} else {
		header = character + " · est arrivé"
		fmt.Fprintf(&description, "Repart <t:%d:R> · <t:%d:F>",
			notification.End.Unix(), notification.End.Unix())

		if inventory := formatInventory(trader.Inventory); inventory != "" {
			fmt.Fprintf(&description, "\n\n**Inventaire** (%d articles)\n%s",
				len(trader.Inventory), inventory)
		} else {
			description.WriteString("\n\n_Inventaire pas encore publié par l'API._")
		}
	}

	return DiscordEmbed{
		Author:      &DiscordEmbedAuthor{Name: header, IconURL: ducatsIcon},
		Title:       location,
		Description: description.String(),
		Color:       0x1ABC9C,
		Thumbnail:   &DiscordEmbedImage{URL: baroIcon},
		Footer:      &DiscordEmbedFooter{Text: "Warframe · Void Trader"},
		Timestamp:   time.Now().Format(time.RFC3339),
	}
}

// formatInventory renders the stock, cheapest first, truncating rather than
// letting Discord reject an over-long description.
func formatInventory(items []VoidTraderItem) string {
	if len(items) == 0 {
		return ""
	}

	sorted := make([]VoidTraderItem, len(items))
	copy(sorted, items)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].Ducats < sorted[j].Ducats })

	shown := sorted
	truncated := 0
	if len(shown) > maxInventoryLines {
		truncated = len(shown) - maxInventoryLines
		shown = shown[:maxInventoryLines]
	}

	lines := make([]string, 0, len(shown)+1)
	for _, item := range shown {
		lines = append(lines, fmt.Sprintf("`%5.0f` ducats · %s", item.Ducats, item.Item))
	}
	if truncated > 0 {
		lines = append(lines, fmt.Sprintf("_… et %d autres articles_", truncated))
	}

	return strings.Join(lines, "\n")
}

// formatSchedule renders the announced upcoming visits, when the API has them.
func formatSchedule(slots []VoidTraderSlot) string {
	if len(slots) == 0 {
		return ""
	}

	lines := make([]string, 0, len(slots))
	for _, slot := range slots {
		expiry, err := time.Parse(time.RFC3339, slot.Expiry)
		if err != nil {
			continue
		}
		lines = append(lines, fmt.Sprintf("%s · jusqu'à <t:%d:R>", slot.Item, expiry.Unix()))
	}

	return strings.Join(lines, "\n")
}

func (bot *VoidTraderBot) sendDiscordWebhook(webhookURL string, payload DiscordWebhook) error {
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
		req.Header.Set("User-Agent", "Warframe-VoidTrader-Bot/1.0")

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

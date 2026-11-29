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

// Invasion structures
type Invasion struct {
	ID            string        `json:"id"`
	Node          string        `json:"node"`
	NodeKey       string        `json:"nodeKey"`
	Desc          string        `json:"desc"`
	Attacker      FactionReward `json:"attacker"`
	Defender      FactionReward `json:"defender"`
	Activation    string        `json:"activation"`
	Count         int           `json:"count"`
	RequiredRuns  int           `json:"requiredRuns"`
	Completion    float64       `json:"completion"`
	Completed     bool          `json:"completed"`
	RewardTypes   []string      `json:"rewardTypes"`
	VSInfestation bool          `json:"vsInfestation"`
}

type FactionReward struct {
	Reward     Reward `json:"reward"`
	Faction    string `json:"faction"`
	FactionKey string `json:"factionKey"`
}

type Reward struct {
	Items        []Item `json:"items"`
	CountedItems []Item `json:"countedItems"`
	Credits      int    `json:"credits"`
	Thumbnail    string `json:"thumbnail"`
	Color        int    `json:"color"`
}

type Item struct {
	Count int    `json:"count"`
	Type  string `json:"type"`
	Key   string `json:"key"`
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

// fetchInvasions passe par le module partage: warframestat tant qu il est frais,
// worldstate de Digital Extremes des qu il decroche.
func (bot *InvasionBot) fetchInvasions(ctx context.Context) ([]Invasion, error) {
	var out []Invasion
	if err := wsFetch(ctx, worldstate.KindInvasions, "https://api.warframestat.us/pc/invasions/", &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (bot *InvasionBot) filterNewInvasions(invasions []Invasion) []Invasion {
	var newInvasions []Invasion

	for _, invasion := range invasions {
		if bot.seenInvasions.Has(invasion.ID) || invasion.Completed {
			continue
		}

		// Check if invasion has valuable rewards
		if bot.hasValuableReward(&invasion) {
			newInvasions = append(newInvasions, invasion)
		}
	}

	return newInvasions
}

// valuableRewardTypes are matched against the API's rewardTypes categories.
var valuableRewardTypes = []string{
	"fieldron", "detonite", "mutagen",
	"wraith", "vandal",
	"catalyst", "reactor", "forma", "exilus",
}

// valuableItemKeywords are matched against the item NAMES instead: the API
// files these rewards under categories too coarse to filter on (a Mutalist
// Alad V Nav Coordinate comes back as "mutalist", a Sheev part as a generic
// category). Before this list, nav_coordinate_role and sheev_role were
// configured but could never fire on their own: such an invasion never passed
// the filter (seen on 2026-11-29 with a running Nav Coordinate invasion).
var valuableItemKeywords = []string{"nav coordinate", "sheev"}

func (bot *InvasionBot) hasValuableReward(invasion *Invasion) bool {
	for _, rewardType := range invasion.RewardTypes {
		for _, valuable := range valuableRewardTypes {
			if strings.Contains(strings.ToLower(rewardType), valuable) {
				return true
			}
		}
	}

	names := strings.ToLower(bot.getRewardString(&invasion.Attacker.Reward) + " | " +
		bot.getRewardString(&invasion.Defender.Reward))
	for _, keyword := range valuableItemKeywords {
		if strings.Contains(names, keyword) {
			return true
		}
	}

	return false
}

func (bot *InvasionBot) sendInvasionNotification(invasion *Invasion) error {
	embed := bot.createInvasionEmbed(invasion)

	// Get all applicable roles and webhooks for this invasion's rewards
	roles, webhooks := bot.getInvasionRolesAndWebhooks(invasion)

	// Build content with all role pings
	content := ""
	if len(roles) > 0 {
		rolePings := make([]string, 0, len(roles))
		for _, roleID := range roles {
			rolePings = append(rolePings, fmt.Sprintf("<@&%s>", roleID))
		}
		content = strings.Join(rolePings, " ")
	}

	webhook := DiscordWebhook{
		Content:   content,
		Username:  "Invasion Bot",
		AvatarURL: invasionIcon,
		Embeds:    []DiscordEmbed{embed},
	}

	if bot.dryRun {
		payload, _ := json.MarshalIndent(webhook, "", "  ")
		fmt.Printf("🧪 Would send:\n%s\n", payload)
		return nil
	}

	// Reward-specific webhooks when configured, otherwise the default one.
	targets := webhooks
	if len(targets) == 0 {
		targets = []string{bot.config.WebhookURL}
	}

	delivered := 0
	var lastErr error
	for _, webhookURL := range targets {
		if err := bot.sendDiscordWebhook(webhookURL, webhook); err != nil {
			log.Printf("❌ Failed to send invasion notification to a webhook: %v", err)
			lastErr = err
			continue
		}
		delivered++
	}

	// Nothing got through: report failure so the invasion is retried.
	if delivered == 0 {
		return fmt.Errorf("no webhook accepted the notification: %w", lastErr)
	}

	// Partial delivery counts as success, otherwise a retry would duplicate the
	// message on the webhooks that already received it.
	if lastErr != nil {
		log.Printf("⚠️ Invasion %s livree a %d/%d webhooks seulement", invasion.ID, delivered, len(targets))
	} else {
		fmt.Printf("📬 Sent invasion notification to %d webhook(s)\n", delivered)
	}

	return nil
}

func (bot *InvasionBot) getRewardString(reward *Reward) string {
	// Build from CountedItems and Items
	var items []string
	for _, item := range reward.CountedItems {
		if item.Count > 1 {
			items = append(items, fmt.Sprintf("%dx %s", item.Count, item.Type))
		} else {
			items = append(items, item.Type)
		}
	}
	for _, item := range reward.Items {
		items = append(items, item.Type)
	}

	if len(items) > 0 {
		return strings.Join(items, ", ")
	}

	// Fallback to credits if available
	if reward.Credits > 0 {
		return fmt.Sprintf("%d crédits", reward.Credits)
	}

	return ""
}

func (bot *InvasionBot) createInvasionEmbed(invasion *Invasion) DiscordEmbed {
	activationTime, _ := time.Parse(time.RFC3339, invasion.Activation)

	attackerReward := bot.getRewardString(&invasion.Attacker.Reward)
	defenderReward := bot.getRewardString(&invasion.Defender.Reward)

	progressBar := bot.createProgressBar(invasion.Completion, 20)

	// Use thumbnail from defender reward if available
	thumbnail := invasion.Defender.Reward.Thumbnail
	if thumbnail == "" {
		thumbnail = invasion.Attacker.Reward.Thumbnail
	}

	var description strings.Builder
	fmt.Fprintf(&description, "**%s** vs **%s**\n",
		invasion.Attacker.Faction, invasion.Defender.Faction)

	if attackerReward != "" {
		fmt.Fprintf(&description, "\n%s — %s", invasion.Attacker.Faction, attackerReward)
	}
	if defenderReward != "" {
		fmt.Fprintf(&description, "\n%s — %s", invasion.Defender.Faction, defenderReward)
	}

	fmt.Fprintf(&description, "\n\n`%s` %.0f %%", progressBar, invasion.Completion)

	return DiscordEmbed{
		Author:      &DiscordEmbedAuthor{Name: "Invasion", IconURL: invasionIcon},
		Title:       invasion.Node,
		Description: description.String(),
		Color:       0xE67E22,
		Thumbnail:   &DiscordEmbedImage{URL: thumbnail},
		Footer:      &DiscordEmbedFooter{Text: "Warframe · Invasions"},
		Timestamp:   activationTime.Format(time.RFC3339),
	}
}

// Resolved through the Fandom API and checked to return 200. The previous
// thumb/64px- variant was a 404, so both the avatar and the author icon were
// silently broken in Discord.
const invasionIcon = "https://static.wikia.nocookie.net/warframe/images/a/ac/Invasion.png"

func (bot *InvasionBot) getInvasionRolesAndWebhooks(invasion *Invasion) ([]string, []string) {
	// Define reward keywords and their corresponding roles
	rewardRoles := map[string]string{
		"fieldron":           "fieldron_role",
		"detonite":           "detonite_role",
		"mutagen":            "mutagen_role",
		"nav coordinate":     "nav_coordinate_role",
		"karak wraith":       "karak_wraith_role",
		"latron wraith":      "latron_wraith_role",
		"strun wraith":       "strun_wraith_role",
		"twin vipers wraith": "twin_vipers_wraith_role",
		"sheev":              "sheev_role",
		"dera vandal":        "dera_vandal_role",
		"snipetron vandal":   "snipetron_vandal_role",
		"orokin catalyst":    "catalyst_role",
		"orokin reactor":     "reactor_role",
		"forma":              "forma_role",
		"exilus adapter":     "exilus_role",
	}

	// Check both attacker and defender rewards
	attackerReward := bot.getRewardString(&invasion.Attacker.Reward)
	defenderReward := bot.getRewardString(&invasion.Defender.Reward)
	rewards := []string{
		strings.ToLower(attackerReward),
		strings.ToLower(defenderReward),
	}

	// Collect all matching roles and webhooks
	var roles []string
	var webhooks []string
	seenRoles := make(map[string]bool)
	seenWebhooks := make(map[string]bool)

	// Add general invasion role if configured
	if bot.config.GeneralRole != "" {
		roles = append(roles, bot.config.GeneralRole)
		seenRoles[bot.config.GeneralRole] = true
	}

	for _, reward := range rewards {
		for keyword, roleKey := range rewardRoles {
			if strings.Contains(reward, keyword) {
				// Get role ID from config
				if roleID, exists := bot.config.InvasionRoles[roleKey]; exists && roleID != "" {
					// Add role if not already seen
					if !seenRoles[roleID] {
						roles = append(roles, roleID)
						seenRoles[roleID] = true
					}
				}

				// Get webhook URL for this role
				if webhookURL, exists := bot.config.InvasionWebhooks[roleKey]; exists && webhookURL != "" {
					// Add webhook if not already seen
					if !seenWebhooks[webhookURL] {
						webhooks = append(webhooks, webhookURL)
						seenWebhooks[webhookURL] = true
					}
				}
			}
		}
	}

	return roles, webhooks
}

func (bot *InvasionBot) createProgressBar(completion float64, length int) string {
	filled := int(completion / 100.0 * float64(length))
	if filled > length {
		filled = length
	}
	if filled < 0 {
		filled = 0
	}

	// No brackets: the caller already wraps the bar in a code span.
	return strings.Repeat("█", filled) + strings.Repeat("░", length-filled)
}

func (bot *InvasionBot) sendDiscordWebhook(webhookURL string, payload DiscordWebhook) error {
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
		req.Header.Set("User-Agent", "Warframe-Invasion-Bot/1.0")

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

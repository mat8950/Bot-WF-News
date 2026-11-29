package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"
)

type Fissure struct {
	ID          string `json:"id"`
	Node        string `json:"node"`
	MissionType string `json:"missionType"`
	Tier        string `json:"tier"`
	Expiry      string `json:"expiry"`
	IsHard      bool   `json:"isHard"`
	IsStorm     bool   `json:"isStorm"`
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

// warframeAPIURL est passee au module worldstate comme source primaire ; le
// module choisit seul entre elle et le repli Digital Extremes.
var warframeAPIURL = "https://api.warframestat.us/pc/fissures"

func (bot *FissuresBot) filterNewFissures(fissures []Fissure) []Fissure {
	var newFissures []Fissure

	for _, fissure := range fissures {
		// Skip if we've already seen this fissure
		if bot.seenFissures.Has(fissure.ID) {
			continue
		}

		// Apply Steel Path filter if enabled
		if bot.config.OnlySteelPath && !fissure.IsHard {
			continue
		}

		// Skip if not in watched nodes (empty watchedNodes means watch all)
		if len(bot.config.WatchedNodes) > 0 {
			nodeMatched := false
			for _, watchedNode := range bot.config.WatchedNodes {
				if strings.Contains(fissure.Node, watchedNode) {
					nodeMatched = true
					break
				}
			}
			if !nodeMatched {
				continue
			}
		}

		///*  */ Skip if not in watched mission types (empty watchedMissionTypes means watch all)
		if len(bot.config.WatchedMissionTypes) > 0 {
			missionTypeMatched := false
			for _, watchedMissionType := range bot.config.WatchedMissionTypes {
				if fissure.MissionType == watchedMissionType {
					missionTypeMatched = true
					break
				}
			}
			if !missionTypeMatched {
				continue
			}
		}

		newFissures = append(newFissures, fissure)
	}

	return newFissures
}

func (bot *FissuresBot) isExpiringSoon(expiry string) bool {
	expiryTime, err := time.Parse(time.RFC3339, expiry)
	if err != nil {
		return false
	}

	timeRemaining := time.Until(expiryTime)
	return timeRemaining < time.Minute
}

func (bot *FissuresBot) sendFissureNotification(fissure *Fissure) error {
	embed := bot.createFissureEmbed(fissure)

	// Collect all applicable role pings
	rolePings := bot.collectRolePings(fissure)
	content := strings.Join(rolePings, " ")

	webhook := DiscordWebhook{
		Content:   content,
		Username:  "Fissures Bot",
		AvatarURL: "https://static.wikia.nocookie.net/warframe/images/e/e8/DEVoid_Key.png",
		Embeds:    []DiscordEmbed{embed},
	}

	if bot.dryRun {
		payload, _ := json.MarshalIndent(webhook, "", "  ")
		fmt.Printf("🧪 Would send:\n%s\n", payload)
		return nil
	}

	return bot.sendDiscordWebhook(bot.config.WebhookURL, webhook)
}

// describeFissure resume une fissure en une ligne de journal :
// « Void Cascade · Tuvul Commons (Zariman) · Omnia SP (6b0c5923...) ».
func describeFissure(f *Fissure) string {
	tier := f.Tier
	if f.IsHard {
		tier += " SP"
	}
	if f.IsStorm {
		tier += " tempete"
	}
	return fmt.Sprintf("%s · %s · %s (%s)", f.MissionType, f.Node, tier, f.ID)
}

// collectRolePings gathers all applicable role pings for a fissure
func (bot *FissuresBot) collectRolePings(fissure *Fissure) []string {
	var pings []string
	seenRoles := make(map[string]bool) // Prevent duplicate pings

	// 1. Add general Steel Path role if configured
	if bot.config.PingRoles.General != "" {
		roleTag := fmt.Sprintf("<@&%s>", bot.config.PingRoles.General)
		pings = append(pings, roleTag)
		seenRoles[bot.config.PingRoles.General] = true
	}

	// 2. Add mission type role if configured
	if roleID, exists := bot.config.PingRoles.MissionTypes[fissure.MissionType]; exists && roleID != "" {
		if !seenRoles[roleID] {
			roleTag := fmt.Sprintf("<@&%s>", roleID)
			pings = append(pings, roleTag)
			seenRoles[roleID] = true
		}
	}

	// 3. Add node-specific roles if configured
	for nodeName, roleID := range bot.config.PingRoles.Nodes {
		if roleID != "" && strings.Contains(fissure.Node, nodeName) {
			if !seenRoles[roleID] {
				roleTag := fmt.Sprintf("<@&%s>", roleID)
				pings = append(pings, roleTag)
				seenRoles[roleID] = true
			}
		}
	}

	return pings
}

const voidKeyIcon = "https://static.wikia.nocookie.net/warframe/images/e/e8/DEVoid_Key.png"

// createFissureEmbed builds a single-block embed. The previous version rendered
// the same expiry three times ("Expire dans", "Fin a", "Temps restant") across
// seven inline fields.
func (bot *FissuresBot) createFissureEmbed(fissure *Fissure) DiscordEmbed {
	expiryTime, _ := time.Parse(time.RFC3339, fissure.Expiry)
	expiry := expiryTime.Unix()

	header := "Fissure du Vide"
	if fissure.IsHard {
		header = "Fissure Steel Path"
	}
	if fissure.IsStorm {
		header += " · Tempête du Vide"
	}

	return DiscordEmbed{
		Author: &DiscordEmbedAuthor{Name: header, IconURL: voidKeyIcon},
		Title:  fissure.Node,
		Description: fmt.Sprintf("**%s** — %s\nExpire <t:%d:R> · <t:%d:t>",
			fissure.MissionType, fissure.Tier, expiry, expiry),
		Color:     bot.getEmbedColor(fissure),
		Thumbnail: &DiscordEmbedImage{URL: voidKeyIcon},
		Footer:    &DiscordEmbedFooter{Text: "Warframe · Fissures"},
		Timestamp: time.Now().Format(time.RFC3339),
	}
}

// getEmbedColor separates Steel Path from normal fissures at a glance.
func (bot *FissuresBot) getEmbedColor(fissure *Fissure) int {
	if fissure.IsHard {
		return 0xC0392B
	}
	return 0x8E7CC3
}

func (bot *FissuresBot) sendDiscordWebhook(webhookURL string, payload DiscordWebhook) error {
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
		req.Header.Set("User-Agent", "Warframe-Fissures-Bot/1.0")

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

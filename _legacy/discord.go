package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"
)

type DiscordWebhook struct {
	Content   string         `json:"content,omitempty"`
	Username  string         `json:"username,omitempty"`
	AvatarURL string         `json:"avatar_url,omitempty"`
	Embeds    []DiscordEmbed `json:"embeds,omitempty"`
}

type DiscordEmbed struct {
	Title       string              `json:"title,omitempty"`
	Description string              `json:"description,omitempty"`
	URL         string              `json:"url,omitempty"`
	Color       int                 `json:"color,omitempty"`
	Image       *DiscordEmbedImage  `json:"image,omitempty"`
	Thumbnail   *DiscordEmbedImage  `json:"thumbnail,omitempty"`
	Author      *DiscordEmbedAuthor `json:"author,omitempty"`
	Footer      *DiscordEmbedFooter `json:"footer,omitempty"`
	Timestamp   string              `json:"timestamp,omitempty"`
	Fields      []DiscordEmbedField `json:"fields,omitempty"`
}

type DiscordEmbedImage struct {
	URL string `json:"url"`
}

type DiscordEmbedAuthor struct {
	Name    string `json:"name"`
	URL     string `json:"url,omitempty"`
	IconURL string `json:"icon_url,omitempty"`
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

func (bot *WarframeBot) sendArchonHuntNotification(archonHunt *ArchonHunt) {
	embed := bot.createArchonHuntEmbed(archonHunt)

	avatarURL := bot.getArchonAvatarURL(archonHunt.Boss)

	webhook := DiscordWebhook{
		Username:  "Warframe Bot",
		AvatarURL: avatarURL,
		Embeds:    []DiscordEmbed{embed},
	}

	if err := bot.sendDiscordWebhook(bot.config.ArchonHuntWebhookURL, webhook); err != nil {
		bot.logger.Log(fmt.Sprintf("❌ Failed to send Archon Hunt notification: %v", err))
	} else {
		bot.logger.Log("📬 Sent Archon Hunt notification")
	}
}

func (bot *WarframeBot) sendHotfixNotification(hotfix *NewsItem) {
	embed := bot.createHotfixEmbed(hotfix)

	webhook := DiscordWebhook{
		Username:  "Warframe Bot",
		AvatarURL: "https://i.imgur.com/example.png", // Default bot avatar
		Embeds:    []DiscordEmbed{embed},
	}

	if err := bot.sendDiscordWebhook(bot.config.HotfixWebhookURL, webhook); err != nil {
		bot.logger.Log(fmt.Sprintf("❌ Failed to send hotfix notification: %v", err))
	} else {
		bot.logger.Log("📬 Sent hotfix notification")
	}
}

func (bot *WarframeBot) sendInvasionNotification(invasion *Invasion) {
	embed := bot.createInvasionEmbed(invasion)

	// Get the role and webhook for this invasion's rewards
	role, webhookURL := bot.getInvasionRoleAndWebhook(invasion)

	content := ""
	if role != "" {
		content = fmt.Sprintf("<@&%s>", role)
	}

	webhook := DiscordWebhook{
		Content:   content,
		Username:  "Warframe Bot",
		AvatarURL: "https://i.imgur.com/example.png", // Default bot avatar
		Embeds:    []DiscordEmbed{embed},
	}

	// Use specific webhook if available, otherwise use default invasion webhook
	targetWebhook := webhookURL
	if targetWebhook == "" {
		targetWebhook = bot.config.InvasionWebhookURL
	}

	if err := bot.sendDiscordWebhook(targetWebhook, webhook); err != nil {
		bot.logger.Log(fmt.Sprintf("❌ Failed to send invasion notification: %v", err))
	} else {
		bot.logger.Log("📬 Sent invasion notification")
	}
}

func (bot *WarframeBot) createArchonHuntEmbed(archonHunt *ArchonHunt) DiscordEmbed {
	// Get crystal name and image based on boss
	crystal, crystalImage := bot.getArchonCrystal(archonHunt.Boss)

	// Parse expiry time
	expiryTime, _ := time.Parse(time.RFC3339, archonHunt.Expiry)
	timestamp := fmt.Sprintf("<t:%d:R>", expiryTime.Unix())

	// Build mission list
	missionList := ""
	for i, mission := range archonHunt.Missions {
		missionType := mission.Type
		if mission.Nightmare {
			missionType += " (Cauchemar)"
		}
		if mission.ArchwingRequired {
			missionType += " (Archwing)"
		}
		missionList += fmt.Sprintf("%d. **%s** - %s\n", i+1, mission.Node, missionType)
	}

	embed := DiscordEmbed{
		Title:       fmt.Sprintf("🏹 Récap Hebdomadaire - Chasse à l'Archonte %s", archonHunt.Boss),
		Description: fmt.Sprintf("Nouvelle semaine de chasse ! Cible : **%s**\nExpire %s", archonHunt.Boss, timestamp),
		Color:       0xFF6B35, // Orange color
		Thumbnail: &DiscordEmbedImage{
			URL: crystalImage,
		},
		Fields: []DiscordEmbedField{
			{
				Name:   "💎 Cristal de la Semaine",
				Value:  crystal,
				Inline: true,
			},
			{
				Name:   "🎯 Missions",
				Value:  missionList,
				Inline: false,
			},
		},
		Footer: &DiscordEmbedFooter{
			Text: "Warframe • Chasse à l'Archonte",
		},
		Timestamp: time.Now().Format(time.RFC3339),
	}

	return embed
}

func (bot *WarframeBot) createHotfixEmbed(hotfix *NewsItem) DiscordEmbed {
	// Parse date
	dateTime, _ := time.Parse(time.RFC3339, hotfix.Date)

	embed := DiscordEmbed{
		Title:       fmt.Sprintf("🔥 %s", hotfix.Message),
		Description: "Nouveau hotfix disponible !",
		URL:         hotfix.Link,
		Color:       0xE74C3C, // Red color for hotfixes
		Image: &DiscordEmbedImage{
			URL: hotfix.ImageLink,
		},
		Footer: &DiscordEmbedFooter{
			Text: "Warframe • Hotfix",
		},
		Timestamp: dateTime.Format(time.RFC3339),
	}

	return embed
}

func (bot *WarframeBot) createInvasionEmbed(invasion *Invasion) DiscordEmbed {
	// Parse activation time
	activationTime, _ := time.Parse(time.RFC3339, invasion.Activation)

	// Build reward description
	attackerReward := invasion.AttackerReward.AsString
	defenderReward := invasion.DefenderReward.AsString

	progressBar := bot.createProgressBar(invasion.Completion, 20)

	embed := DiscordEmbed{
		Title:       fmt.Sprintf("⚔️ Invasion - %s", invasion.Node),
		Description: fmt.Sprintf("**%s** vs **%s**", invasion.AttackerFaction, invasion.DefenderFaction),
		Color:       0x9B59B6, // Purple color for invasions
		Fields: []DiscordEmbedField{
			{
				Name:   fmt.Sprintf("🏆 %s", invasion.AttackerFaction),
				Value:  attackerReward,
				Inline: true,
			},
			{
				Name:   fmt.Sprintf("🏆 %s", invasion.DefenderFaction),
				Value:  defenderReward,
				Inline: true,
			},
			{
				Name:   "📊 Progression",
				Value:  fmt.Sprintf("%s\n%.1f%% terminé", progressBar, invasion.Completion),
				Inline: false,
			},
		},
		Footer: &DiscordEmbedFooter{
			Text: "Warframe • Invasion",
		},
		Timestamp: activationTime.Format(time.RFC3339),
	}

	return embed
}

func (bot *WarframeBot) getArchonAvatarURL(boss string) string {
	avatars := map[string]string{
		"Boreal": "https://static.wikia.nocookie.net/warframe/images/d/d5/ArchonBoreal.png",
		"Nira":   "https://static.wikia.nocookie.net/warframe/images/c/c1/ArchonNira.png",
		"Amar":   "https://static.wikia.nocookie.net/warframe/images/1/1f/ArchonAmar.png",
	}

	if url, exists := avatars[boss]; exists {
		return url
	}
	return "https://i.imgur.com/example.png" // Default avatar
}

func (bot *WarframeBot) getArchonCrystal(boss string) (string, string) {
	crystals := map[string]struct {
		name  string
		image string
	}{
		"Boreal": {"Cristal Boréal", "https://static.wikia.nocookie.net/warframe/images/b/b0/BorealCrystal.png"},
		"Nira":   {"Cristal Nira", "https://static.wikia.nocookie.net/warframe/images/n/n1/NiraCrystal.png"},
		"Amar":   {"Cristal Amar", "https://static.wikia.nocookie.net/warframe/images/a/a2/AmarCrystal.png"},
	}

	if crystal, exists := crystals[boss]; exists {
		return crystal.name, crystal.image
	}
	return "Cristal Inconnu", ""
}

func (bot *WarframeBot) getInvasionRoleAndWebhook(invasion *Invasion) (string, string) {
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
	rewards := []string{
		strings.ToLower(invasion.AttackerReward.AsString),
		strings.ToLower(invasion.DefenderReward.AsString),
	}

	for _, reward := range rewards {
		for keyword, roleKey := range rewardRoles {
			if strings.Contains(reward, keyword) {
				// Get role ID from config
				if roleID, exists := bot.config.InvasionRoles[roleKey]; exists {
					// Get webhook URL for this role
					webhookURL := bot.config.InvasionWebhooks[roleKey]
					return roleID, webhookURL
				}
			}
		}
	}

	return "", ""
}

func (bot *WarframeBot) createProgressBar(completion float64, length int) string {
	filled := int(completion / 100.0 * float64(length))
	if filled > length {
		filled = length
	}
	if filled < 0 {
		filled = 0
	}

	bar := strings.Repeat("█", filled) + strings.Repeat("░", length-filled)
	return fmt.Sprintf("[%s]", bar)
}

func (bot *WarframeBot) sendDiscordWebhook(webhookURL string, payload DiscordWebhook) error {
	jsonData, err := json.Marshal(payload)
	if err != nil {
		return err
	}

	req, err := http.NewRequest("POST", webhookURL, bytes.NewBuffer(jsonData))
	if err != nil {
		return err
	}

	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "Warframe-Bot/1.0")

	resp, err := bot.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("webhook returned status %d", resp.StatusCode)
	}

	return nil
}

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"
)

// Sources of the weekly reset. Each is fetched independently so one dead
// endpoint degrades the digest instead of cancelling it.
const (
	steelPathURL  = "https://api.warframestat.us/pc/steelPath"
	archimedeaURL = "https://api.warframestat.us/pc/archimedeas"
	nightwaveURL  = "https://api.warframestat.us/pc/nightwave"
	clanURL       = "https://api.warframestat.us/pc/clanWeeklyInitiative"
	// La chasse aux Archontes n'est pas annoncee par ce bot — elle a son propre
	// binaire. On la lit uniquement pour savoir quelle couleur d'eclat la
	// semaine rapporte, information deterministe et verifiable.
	archonHuntURL = "https://api.warframestat.us/pc/archonHunt"

	// Resolved through the Fandom API and each checked to return 200.
	teshinIcon  = "https://static.wikia.nocookie.net/warframe/images/7/7f/Teshin.png"
	essenceIcon = "https://static.wikia.nocookie.net/warframe/images/1/10/SteelEssence.png"
)

// SteelPath is Teshin's weekly offer at Iron Wake.
type SteelPath struct {
	CurrentReward *SteelPathReward `json:"currentReward"`
	Activation    string           `json:"activation"`
	Expiry        string           `json:"expiry"`
	Remaining     string           `json:"remaining"`
}

type SteelPathReward struct {
	Name string  `json:"name"`
	Cost float64 `json:"cost"`
}

// Archimedea covers both weekly Archimedea variants. The API's "type" field
// comes back mangled ("C T_ L A B"), so it is normalised before display.
type Archimedea struct {
	ID                string               `json:"id"`
	Type              string               `json:"type"`
	TypeKey           string               `json:"typeKey"`
	Expiry            string               `json:"expiry"`
	Missions          []ArchimedeaMission  `json:"missions"`
	PersonalModifiers []ArchimedeaModifier `json:"personalModifiers"`
}

type ArchimedeaMission struct {
	MissionType string `json:"missionType"`
	Faction     string `json:"faction"`
}

type ArchimedeaModifier struct {
	Name        string `json:"name"`
	Description string `json:"description"`
}

type Nightwave struct {
	Season           int                  `json:"season"`
	ActiveChallenges []NightwaveChallenge `json:"activeChallenges"`
}

type NightwaveChallenge struct {
	Title      string `json:"title"`
	Desc       string `json:"desc"`
	IsDaily    bool   `json:"isDaily"`
	IsElite    bool   `json:"isElite"`
	Reputation int    `json:"reputation"`
}

// ClanInitiative mirrors the clanWeeklyInitiative payload. Note "rewwards":
// the typo is in the API, not here.
type ClanInitiative struct {
	Week        int          `json:"week"`
	BonusRegion string       `json:"bonusRegion"`
	Expiry      string       `json:"expiry"`
	Rewards     []ClanReward `json:"rewwards"`
}

type ClanReward struct {
	PointThreshold int    `json:"PointThreshold"`
	ItemCount      int    `json:"ItemCount"`
	Reward         string `json:"Reward"`
}

// WeeklySnapshot is everything the digest needs. Any field may be nil when its
// endpoint failed; the renderer skips those sections and says so.
type WeeklySnapshot struct {
	SteelPath  *SteelPath
	Archimedea []Archimedea
	Nightwave  *Nightwave
	Clan       *ClanInitiative
	ArchonBoss string   // boss de la chasse en cours, pour la couleur d'eclat
	Failed     []string // human-readable names of the sources that did not answer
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
	Color       int                 `json:"color,omitempty"`
	Thumbnail   *DiscordEmbedImage  `json:"thumbnail,omitempty"`
	Footer      *DiscordEmbedFooter `json:"footer,omitempty"`
	Timestamp   string              `json:"timestamp,omitempty"`
}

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

// fetchJSON decodes one endpoint into out.
func (bot *ResetBot) fetchJSON(ctx context.Context, url string, out interface{}) error {
	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return fmt.Errorf("creating request: %w", err)
	}
	req.Header.Set("User-Agent", "Warframe-Reset-Bot/1.0")

	resp, err := bot.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("making request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("API returned status %d", resp.StatusCode)
	}

	return json.NewDecoder(resp.Body).Decode(out)
}

// fetchSnapshot gathers every source, recording rather than propagating
// individual failures: a missing Nightwave must not cost the Teshin reset.
func (bot *ResetBot) fetchSnapshot(ctx context.Context) *WeeklySnapshot {
	snapshot := &WeeklySnapshot{}

	var steelPath SteelPath
	if err := bot.fetchJSON(ctx, steelPathURL, &steelPath); err != nil {
		snapshot.Failed = append(snapshot.Failed, "Teshin")
	} else {
		snapshot.SteelPath = &steelPath
	}

	var archimedea []Archimedea
	if err := bot.fetchJSON(ctx, archimedeaURL, &archimedea); err != nil {
		snapshot.Failed = append(snapshot.Failed, "Archimedea")
	} else {
		snapshot.Archimedea = archimedea
	}

	var nightwave Nightwave
	if err := bot.fetchJSON(ctx, nightwaveURL, &nightwave); err != nil {
		snapshot.Failed = append(snapshot.Failed, "Nightwave")
	} else {
		snapshot.Nightwave = &nightwave
	}

	var clan ClanInitiative
	if err := bot.fetchJSON(ctx, clanURL, &clan); err != nil {
		snapshot.Failed = append(snapshot.Failed, "Initiative de clan")
	} else {
		snapshot.Clan = &clan
	}

	// Source facultative : son absence retire une ligne du digest, elle ne le
	// degrade pas au point d'etre signalee comme une panne.
	var hunt struct {
		Boss string `json:"boss"`
	}
	if err := bot.fetchJSON(ctx, archonHuntURL, &hunt); err == nil {
		snapshot.ArchonBoss = hunt.Boss
	}

	return snapshot
}

// periodKey identifies the current week. The clan initiative exposes a plain
// week counter, which is the cleanest marker; the expiries are fallbacks. An
// empty result means "not enough data to tell", so nothing is posted.
func (s *WeeklySnapshot) periodKey() string {
	if s.Clan != nil && s.Clan.Week > 0 {
		return fmt.Sprintf("week-%d", s.Clan.Week)
	}
	if s.SteelPath != nil && s.SteelPath.Expiry != "" {
		return "steelpath-" + s.SteelPath.Expiry
	}
	if len(s.Archimedea) > 0 && s.Archimedea[0].Expiry != "" {
		return "archimedea-" + s.Archimedea[0].Expiry
	}
	return ""
}

// resetAt returns when the current week ends, for the countdown line.
func (s *WeeklySnapshot) resetAt() (time.Time, bool) {
	for _, candidate := range []string{
		valueOr(s.Clan != nil, func() string { return s.Clan.Expiry }),
		valueOr(s.SteelPath != nil, func() string { return s.SteelPath.Expiry }),
	} {
		if candidate == "" {
			continue
		}
		if parsed, err := time.Parse(time.RFC3339, candidate); err == nil {
			return parsed, true
		}
	}
	return time.Time{}, false
}

func valueOr(ok bool, get func() string) string {
	if !ok {
		return ""
	}
	return get()
}

// normaliseArchimedeaKey turns the API's mangled "C T_ L A B" into "CT_LAB",
// then into a readable label for the two variants observed on 2026-08-20.
// An unknown key is shown as-is rather than guessed at.
func normaliseArchimedeaKey(raw string) string {
	compact := strings.ReplaceAll(raw, " ", "")
	switch compact {
	case "CT_LAB":
		return "Deep Archimedea"
	case "CT_HEX":
		return "Temporal Archimedea"
	case "":
		return "Archimedea"
	default:
		return "Archimedea " + compact
	}
}

// cleanRewardName strips the internal /Lotus/... path down to its last segment.
func cleanRewardName(raw string) string {
	if raw == "" {
		return ""
	}
	parts := strings.Split(raw, "/")
	return parts[len(parts)-1]
}

func (bot *ResetBot) buildDigest(snapshot *WeeklySnapshot) DiscordEmbed {
	var body strings.Builder

	if resetAt, ok := snapshot.resetAt(); ok {
		fmt.Fprintf(&body, "Prochain reset <t:%d:R> · <t:%d:F>\n", resetAt.Unix(), resetAt.Unix())
	}

	if sp := snapshot.SteelPath; sp != nil && sp.CurrentReward != nil {
		fmt.Fprintf(&body, "\n**Teshin — Iron Wake**\n%s · `%.0f` essences\n",
			sp.CurrentReward.Name, sp.CurrentReward.Cost)
	}

	for _, arch := range snapshot.Archimedea {
		fmt.Fprintf(&body, "\n**%s**\n", normaliseArchimedeaKey(arch.TypeKey))
		for _, mission := range arch.Missions {
			fmt.Fprintf(&body, "· %s — %s\n", mission.MissionType, mission.Faction)
		}
		for _, modifier := range dedupeModifiers(arch.PersonalModifiers) {
			fmt.Fprintf(&body, "`%s` %s\n", modifier.Name, modifier.Description)
		}
	}

	if nw := snapshot.Nightwave; nw != nil {
		weekly, elite := splitChallenges(nw.ActiveChallenges)
		if len(weekly)+len(elite) > 0 {
			fmt.Fprintf(&body, "\n**Nightwave — saison %d**\n", nw.Season)
			for _, c := range weekly {
				fmt.Fprintf(&body, "· %s — %s\n", c.Title, c.Desc)
			}
			for _, c := range elite {
				fmt.Fprintf(&body, "· **%s** (élite) — %s\n", c.Title, c.Desc)
			}
		}
	}

	if clan := snapshot.Clan; clan != nil && clan.BonusRegion != "" {
		fmt.Fprintf(&body, "\n**Initiative de clan — semaine %d**\nRégion bonus : %s\n",
			clan.Week, clan.BonusRegion)
		for _, reward := range clan.Rewards {
			if name := cleanRewardName(reward.Reward); name != "" {
				fmt.Fprintf(&body, "`%d pts` %s ×%d\n", reward.PointThreshold, humanise(name), reward.ItemCount)
			}
		}
	}

	// Section des eclats d'Archonte. Voir shard.go.
	week := 0
	if snapshot.Clan != nil {
		week = snapshot.Clan.Week
	}
	body.WriteString(bot.renderShards(week, snapshot.ArchonBoss))

	if len(snapshot.Failed) > 0 {
		fmt.Fprintf(&body, "\n_Sources indisponibles : %s._", strings.Join(snapshot.Failed, ", "))
	}

	description := body.String()
	if len(description) > 4000 {
		description = description[:4000] + "\n_…tronqué._"
	}

	return DiscordEmbed{
		Author:      &DiscordEmbedAuthor{Name: "Reset hebdomadaire", IconURL: essenceIcon},
		Title:       "Nouvelle semaine Warframe",
		Description: description,
		Color:       0xB8860B,
		Thumbnail:   &DiscordEmbedImage{URL: teshinIcon},
		Footer:      &DiscordEmbedFooter{Text: "Warframe · Reset hebdo"},
		Timestamp:   time.Now().Format(time.RFC3339),
	}
}

// splitChallenges separates weekly from weekly-elite, dropping the dailies:
// this digest is about the weekly reset.
func splitChallenges(all []NightwaveChallenge) (weekly, elite []NightwaveChallenge) {
	for _, c := range all {
		switch {
		case c.IsDaily:
			continue
		case isPlaceholder(c.Desc) || isPlaceholder(c.Title):
			continue
		case c.IsElite:
			elite = append(elite, c)
		default:
			weekly = append(weekly, c)
		}
	}
	return weekly, elite
}

// dedupeModifiers drops repeats: the API can list the same modifier twice, and
// two identical lines in a row read as a rendering bug.
func dedupeModifiers(mods []ArchimedeaModifier) []ArchimedeaModifier {
	seen := make(map[string]bool, len(mods))
	out := make([]ArchimedeaModifier, 0, len(mods))
	for _, m := range mods {
		if seen[m.Name] {
			continue
		}
		seen[m.Name] = true
		out = append(out, m)
	}
	return out
}

// humanise turns an internal CamelCase name into spaced words:
// "SyndicateTeamHealTotem" -> "Syndicate Team Heal Totem".
func humanise(name string) string {
	var out strings.Builder
	for i, r := range name {
		if i > 0 && r >= 'A' && r <= 'Z' {
			prev := rune(name[i-1])
			if prev < 'A' || prev > 'Z' {
				out.WriteRune(' ')
			}
		}
		out.WriteRune(r)
	}
	return out.String()
}

// isPlaceholder spots strings the API has not filled in yet: Digital Extremes
// ships "[PH] ..." stubs that must not reach a Discord message.
func isPlaceholder(text string) bool {
	return strings.Contains(text, "[PH]")
}

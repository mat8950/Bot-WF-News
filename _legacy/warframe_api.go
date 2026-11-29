package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"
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

type Mission struct {
	Node             string `json:"node"`
	NodeKey          string `json:"nodeKey"`
	Type             string `json:"type"`
	TypeKey          string `json:"typeKey"`
	Nightmare        bool   `json:"nightmare"`
	ArchwingRequired bool   `json:"archwingRequired"`
}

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

// Invasion structures
type Invasion struct {
	ID              string   `json:"id"`
	Node            string   `json:"node"`
	NodeKey         string   `json:"nodeKey"`
	Desc            string   `json:"desc"`
	AttackerReward  Reward   `json:"attackerReward"`
	DefenderReward  Reward   `json:"defenderReward"`
	AttackerFaction string   `json:"attackerFaction"`
	DefenderFaction string   `json:"defenderFaction"`
	Activation      string   `json:"activation"`
	Count           int      `json:"count"`
	RequiredRuns    int      `json:"requiredRuns"`
	Completion      float64  `json:"completion"`
	Completed       bool     `json:"completed"`
	Eta             string   `json:"eta"`
	RewardTypes     []string `json:"rewardTypes"`
	VSInfestation   bool     `json:"vsInfestation"`
}

type Reward struct {
	Items        []Item `json:"items"`
	CountedItems []Item `json:"countedItems"`
	Credits      int    `json:"credits"`
	AsString     string `json:"asString"`
	ItemString   string `json:"itemString"`
	Thumbnail    string `json:"thumbnail"`
	Color        int    `json:"color"`
}

type Item struct {
	Count int    `json:"count"`
	Type  string `json:"type"`
	Key   string `json:"key"`
}

func (bot *WarframeBot) checkAll(ctx context.Context) {
	bot.logger.Log("🔍 Checking all Warframe content...")

	// Check for weekly Archon Hunt recap (only on Mondays)
	now := time.Now()
	if now.Weekday() == time.Monday {
		dayOfYear := now.YearDay()
		if bot.lastArchonDay != dayOfYear {
			bot.checkArchonHunt(ctx)
			bot.lastArchonDay = dayOfYear
			bot.saveSeenData()
		}
	}

	// Check for hotfixes
	bot.checkHotfixes(ctx)

	// Check for invasions
	bot.checkInvasions(ctx)
}

func (bot *WarframeBot) checkArchonHunt(ctx context.Context) {
	bot.logger.Log("🏹 Checking Archon Hunt...")

	archonHunt, err := bot.fetchArchonHunt(ctx)
	if err != nil {
		bot.logger.Log(fmt.Sprintf("❌ Error fetching Archon Hunt: %v", err))
		return
	}

	if archonHunt != nil && archonHunt.Active {
		bot.sendArchonHuntNotification(archonHunt)
	}
}

func (bot *WarframeBot) checkHotfixes(ctx context.Context) {
	bot.logger.Log("🔥 Checking for hotfixes...")

	news, err := bot.fetchNews(ctx)
	if err != nil {
		bot.logger.Log(fmt.Sprintf("❌ Error fetching news: %v", err))
		return
	}

	newHotfixes := bot.filterNewHotfixes(news)
	if len(newHotfixes) > 0 {
		for _, hotfix := range newHotfixes {
			bot.sendHotfixNotification(&hotfix)
			bot.seenHotfixes[hotfix.ID] = true
		}
		bot.saveSeenData()
		bot.logger.Log(fmt.Sprintf("📬 Sent %d hotfix notifications", len(newHotfixes)))
	}
}

func (bot *WarframeBot) checkInvasions(ctx context.Context) {
	bot.logger.Log("⚔️ Checking invasions...")

	invasions, err := bot.fetchInvasions(ctx)
	if err != nil {
		bot.logger.Log(fmt.Sprintf("❌ Error fetching invasions: %v", err))
		return
	}

	newInvasions := bot.filterNewInvasions(invasions)
	if len(newInvasions) > 0 {
		for _, invasion := range newInvasions {
			bot.sendInvasionNotification(&invasion)
			bot.seenInvasions[invasion.ID] = true
		}
		bot.saveSeenData()
		bot.logger.Log(fmt.Sprintf("📬 Sent %d invasion notifications", len(newInvasions)))
	}
}

func (bot *WarframeBot) fetchArchonHunt(ctx context.Context) (*ArchonHunt, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", "https://api.warframestat.us/pc/archonHunt/", nil)
	if err != nil {
		return nil, err
	}

	req.Header.Set("User-Agent", "Warframe-Bot/1.0")

	resp, err := bot.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("API returned status %d", resp.StatusCode)
	}

	var archonHunt ArchonHunt
	if err := json.NewDecoder(resp.Body).Decode(&archonHunt); err != nil {
		return nil, err
	}

	return &archonHunt, nil
}

func (bot *WarframeBot) fetchNews(ctx context.Context) ([]NewsItem, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", "https://api.warframestat.us/pc/news/", nil)
	if err != nil {
		return nil, err
	}

	req.Header.Set("User-Agent", "Warframe-Bot/1.0")

	resp, err := bot.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("API returned status %d", resp.StatusCode)
	}

	var news []NewsItem
	if err := json.NewDecoder(resp.Body).Decode(&news); err != nil {
		return nil, err
	}

	return news, nil
}

func (bot *WarframeBot) fetchInvasions(ctx context.Context) ([]Invasion, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", "https://api.warframestat.us/pc/invasions/", nil)
	if err != nil {
		return nil, err
	}

	req.Header.Set("User-Agent", "Warframe-Bot/1.0")

	resp, err := bot.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("API returned status %d", resp.StatusCode)
	}

	var invasions []Invasion
	if err := json.NewDecoder(resp.Body).Decode(&invasions); err != nil {
		return nil, err
	}

	return invasions, nil
}

func (bot *WarframeBot) filterNewHotfixes(news []NewsItem) []NewsItem {
	var newHotfixes []NewsItem

	for _, item := range news {
		if bot.seenHotfixes[item.ID] {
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

func (bot *WarframeBot) filterNewInvasions(invasions []Invasion) []Invasion {
	var newInvasions []Invasion

	for _, invasion := range invasions {
		if bot.seenInvasions[invasion.ID] || invasion.Completed {
			continue
		}

		// Check if invasion has valuable rewards
		if bot.hasValuableReward(&invasion) {
			newInvasions = append(newInvasions, invasion)
		}
	}

	return newInvasions
}

func (bot *WarframeBot) hasValuableReward(invasion *Invasion) bool {
	valuableRewards := []string{
		"fieldron", "detonite", "mutagen", "nav coordinate",
		"karak wraith", "latron wraith", "strun wraith", "twin vipers wraith",
		"sheev", "dera vandal", "snipetron vandal",
		"orokin catalyst", "orokin reactor", "forma", "exilus adapter",
	}

	// Check attacker rewards
	for _, reward := range valuableRewards {
		if strings.Contains(strings.ToLower(invasion.AttackerReward.AsString), reward) {
			return true
		}
	}

	// Check defender rewards
	for _, reward := range valuableRewards {
		if strings.Contains(strings.ToLower(invasion.DefenderReward.AsString), reward) {
			return true
		}
	}

	return false
}

func (bot *WarframeBot) loadSeenData() {
	// Load seen invasions
	if file, err := os.Open("seen_invasions.json"); err == nil {
		defer file.Close()
		if err := json.NewDecoder(file).Decode(&bot.seenInvasions); err != nil {
			bot.logger.Log("Warning: Failed to load seen invasions")
		}
	}

	// Load seen hotfixes
	if file, err := os.Open("seen_hotfixes.json"); err == nil {
		defer file.Close()
		if err := json.NewDecoder(file).Decode(&bot.seenHotfixes); err != nil {
			bot.logger.Log("Warning: Failed to load seen hotfixes")
		}
	}

	// Load last archon day
	if file, err := os.Open("last_archon_day.json"); err == nil {
		defer file.Close()
		var data struct {
			LastArchonDay int `json:"last_archon_day"`
		}
		if err := json.NewDecoder(file).Decode(&data); err == nil {
			bot.lastArchonDay = data.LastArchonDay
		}
	}
}

func (bot *WarframeBot) saveSeenData() {
	// Save seen invasions
	if file, err := os.Create("seen_invasions.json"); err == nil {
		defer file.Close()
		json.NewEncoder(file).Encode(bot.seenInvasions)
	}

	// Save seen hotfixes
	if file, err := os.Create("seen_hotfixes.json"); err == nil {
		defer file.Close()
		json.NewEncoder(file).Encode(bot.seenHotfixes)
	}

	// Save last archon day
	if file, err := os.Create("last_archon_day.json"); err == nil {
		defer file.Close()
		data := struct {
			LastArchonDay int `json:"last_archon_day"`
		}{
			LastArchonDay: bot.lastArchonDay,
		}
		json.NewEncoder(file).Encode(data)
	}
}

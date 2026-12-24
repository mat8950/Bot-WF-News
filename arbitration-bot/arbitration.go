package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	wflog "warframe-log"
)

// Arbitrations are not exposed by the public worldstate API (it returns a
// permanently expired SolNode000 placeholder), so we resolve them ourselves
// from a precomputed rotation schedule plus the node lookup table.
const (
	scheduleURL = "https://browse.wf/arbys.txt"
	solNodesURL = "https://raw.githubusercontent.com/WFCD/warframe-worldstate-data/master/data/solNodes.json"

	scheduleCacheFile = "arbitration_schedule.txt"
	solNodesCacheFile = "sol_nodes.json"

	arbitrationImage = "https://static.wikia.nocookie.net/warframe/images/c/cd/Arbitrations.png"
	vitusEssenceIcon = "https://static.wikia.nocookie.net/warframe/images/b/b9/VitusEssence.png"

	// How far ahead to scan when collecting only high-tier upcoming missions.
	upcomingScanHorizon = 24 * 7
)

var factionIcons = map[string]string{
	"Grineer":  "https://static.wikia.nocookie.net/warframe/images/6/64/Grineer.png",
	"Corpus":   "https://static.wikia.nocookie.net/warframe/images/0/05/Corpus.png",
	"Infested": "https://static.wikia.nocookie.net/warframe/images/c/c4/Infested.png",
}

// SolNode is one entry of the WFCD node lookup table, e.g.
// "SolNode211": {"value": "Ose (Europa)", "enemy": "Corpus", "type": "Interception"}
type SolNode struct {
	Value string `json:"value"`
	Enemy string `json:"enemy"`
	Type  string `json:"type"`
}

// ScheduleEntry is one line of arbys.txt: a start timestamp and the node key.
type ScheduleEntry struct {
	Start   int64
	NodeKey string
}

type Arbitration struct {
	NodeKey string
	Node    string // "Ose"
	Planet  string // "Europa"
	Enemy   string
	Type    string
	Start   time.Time
	End     time.Time
}

func (a *Arbitration) Key() string {
	return fmt.Sprintf("%d-%s", a.Start.Unix(), a.NodeKey)
}

func (a *Arbitration) FullName() string {
	if a.Planet == "" {
		return a.Node
	}
	return fmt.Sprintf("%s (%s)", a.Node, a.Planet)
}

// Notification is the single message a slot may produce.
type Notification struct {
	Kind     string // "start", "advance" or "quiet"
	Current  *Arbitration
	Subject  *Arbitration // the mission the message is about
	Upcoming []*Arbitration
	Ping     bool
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

// refreshStaticData reloads the schedule and node table, falling back to the
// on-disk cache so a restart during an upstream outage still works.
func (bot *ArbitrationBot) refreshStaticData(ctx context.Context) error {
	scheduleBody, err := bot.fetchWithCache(ctx, scheduleURL, scheduleCacheFile, func(body []byte) error {
		_, err := parseSchedule(body)
		return err
	})
	if err != nil {
		return fmt.Errorf("loading schedule: %w", err)
	}

	schedule, err := parseSchedule(scheduleBody)
	if err != nil {
		return fmt.Errorf("parsing schedule: %w", err)
	}

	solNodesBody, err := bot.fetchWithCache(ctx, solNodesURL, solNodesCacheFile, func(body []byte) error {
		var probe map[string]SolNode
		if err := json.Unmarshal(body, &probe); err != nil {
			return err
		}
		if len(probe) == 0 {
			return fmt.Errorf("node table is empty")
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("loading sol nodes: %w", err)
	}

	solNodes := make(map[string]SolNode)
	if err := json.Unmarshal(solNodesBody, &solNodes); err != nil {
		return fmt.Errorf("parsing sol nodes: %w", err)
	}

	bot.schedule = schedule
	bot.solNodes = solNodes
	bot.dataFetchedAt = time.Now()

	log.Printf("📚 Loaded %d scheduled arbitrations and %d nodes", len(schedule), len(solNodes))
	return nil
}

// fetchWithCache downloads url, falling back to the on-disk copy. The payload
// is validated *before* being cached: a 200 carrying garbage would otherwise
// poison the cache and keep failing across restarts.
func (bot *ArbitrationBot) fetchWithCache(ctx context.Context, url, cacheFile string, validate func([]byte) error) ([]byte, error) {
	body, err := bot.fetch(ctx, url)
	switch {
	case err != nil:
		log.Printf("⚠️ Fetch of %s failed (%v), falling back to cache", url, err)
	case validate(body) != nil:
		log.Printf("⚠️ %s returned unusable data (%v), falling back to cache", url, validate(body))
	default:
		if writeErr := os.WriteFile(cacheFile, body, 0o600); writeErr != nil {
			log.Printf("⚠️ Failed to cache %s: %v", cacheFile, writeErr)
		}
		return body, nil
	}

	cached, cacheErr := os.ReadFile(cacheFile)
	if cacheErr != nil {
		return nil, fmt.Errorf("fetch unusable and no cache available: %w", cacheErr)
	}
	if validateErr := validate(cached); validateErr != nil {
		return nil, fmt.Errorf("cached %s is corrupt: %w", cacheFile, validateErr)
	}
	return cached, nil
}

func (bot *ArbitrationBot) fetch(ctx context.Context, url string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return nil, fmt.Errorf("creating request: %w", err)
	}

	req.Header.Set("User-Agent", "Warframe-Arbitration-Bot/1.0")

	resp, err := bot.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("making request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("API returned status %d", resp.StatusCode)
	}

	return io.ReadAll(resp.Body)
}

// parseSchedule reads "<unix timestamp>,<node key>" lines, sorted ascending.
func parseSchedule(body []byte) ([]ScheduleEntry, error) {
	var entries []ScheduleEntry

	scanner := bufio.NewScanner(bytes.NewReader(body))
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}

		parts := strings.SplitN(line, ",", 2)
		if len(parts) != 2 {
			continue
		}

		start, err := strconv.ParseInt(strings.TrimSpace(parts[0]), 10, 64)
		if err != nil {
			continue
		}

		entries = append(entries, ScheduleEntry{Start: start, NodeKey: strings.TrimSpace(parts[1])})
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}

	if len(entries) == 0 {
		return nil, fmt.Errorf("schedule is empty")
	}

	sort.Slice(entries, func(i, j int) bool { return entries[i].Start < entries[j].Start })
	return entries, nil
}

// arbitrationAt resolves the schedule slot at index i, or nil when the index is
// out of range or the node is unknown.
func (bot *ArbitrationBot) arbitrationAt(i int) *Arbitration {
	if i < 0 || i >= len(bot.schedule) {
		return nil
	}

	entry := bot.schedule[i]

	end := entry.Start + 3600
	if i+1 < len(bot.schedule) {
		end = bot.schedule[i+1].Start
	}

	node, ok := bot.solNodes[entry.NodeKey]
	if !ok {
		log.Printf("⚠️ Unknown node key %s", entry.NodeKey)
		return nil
	}

	name, planet := splitNodeName(node.Value)

	return &Arbitration{
		NodeKey: entry.NodeKey,
		Node:    name,
		Planet:  planet,
		Enemy:   node.Enemy,
		Type:    node.Type,
		Start:   time.Unix(entry.Start, 0),
		End:     time.Unix(end, 0),
	}
}

// indexAt returns the index of the slot active at unix time ts, or -1.
func (bot *ArbitrationBot) indexAt(ts int64) int {
	idx := sort.Search(len(bot.schedule), func(i int) bool { return bot.schedule[i].Start > ts })
	if idx == 0 {
		return -1 // schedule starts in the future
	}
	return idx - 1
}

// currentArbitration returns the arbitration active at t, or nil if t falls
// outside the schedule or the node is unknown.
func (bot *ArbitrationBot) currentArbitration(t time.Time) *Arbitration {
	idx := bot.indexAt(t.Unix())
	if idx < 0 {
		return nil
	}

	arbitration := bot.arbitrationAt(idx)
	if arbitration == nil || !t.Before(arbitration.End) {
		return nil // gap in the schedule, nothing running
	}

	return arbitration
}

// upcomingFrom collects the slots to list in the embed, honouring
// upcoming_display and upcoming_count.
func (bot *ArbitrationBot) upcomingFrom(startIdx int) []*Arbitration {
	count := bot.config.UpcomingCount
	if count <= 0 || bot.config.UpcomingDisplay == UpcomingNone {
		return nil
	}

	var upcoming []*Arbitration

	switch bot.config.UpcomingDisplay {
	case UpcomingAll:
		for i := startIdx; i < startIdx+count; i++ {
			if arbitration := bot.arbitrationAt(i); arbitration != nil {
				upcoming = append(upcoming, arbitration)
			}
		}
	case UpcomingHighTier:
		for i := startIdx; i < startIdx+upcomingScanHorizon && len(upcoming) < count; i++ {
			arbitration := bot.arbitrationAt(i)
			if arbitration != nil && bot.isPingTier(bot.tierOf(arbitration)) {
				upcoming = append(upcoming, arbitration)
			}
		}
	}

	return upcoming
}

// decideNotification picks the single message this slot should produce, or nil
// to stay silent.
func (bot *ArbitrationBot) decideNotification(current *Arbitration) *Notification {
	idx := bot.indexAt(current.Start.Unix())
	if idx < 0 {
		return nil
	}

	build := func(kind string, subject *Arbitration, ping bool) *Notification {
		return &Notification{
			Kind:     kind,
			Current:  current,
			Subject:  subject,
			Ping:     ping,
			Upcoming: bot.upcomingFrom(idx + 1),
		}
	}

	// 1. A ping-worthy mission is live right now.
	if bot.config.PingOnStart && bot.isPingTier(bot.tierOf(current)) && bot.matchesFilters(current) {
		return build("start", current, true)
	}

	// 2. A ping-worthy mission starts advance_notice_hours slots from now.
	if bot.config.AdvanceNoticeHours > 0 {
		ahead := bot.arbitrationAt(idx + bot.config.AdvanceNoticeHours)
		if ahead != nil && bot.isPingTier(bot.tierOf(ahead)) && bot.matchesFilters(ahead) {
			return build("advance", ahead, true)
		}
	}

	// 3. Quiet hours: post something pingless, or nothing at all.
	switch bot.config.QuietMode {
	case QuietSilentAll:
		return build("quiet", current, false)
	case QuietBTierOnly:
		if bot.tierOf(current) == "B" {
			return build("quiet", current, false)
		}
	}

	return nil
}

// splitNodeName turns "Ose (Europa)" into ("Ose", "Europa").
func splitNodeName(value string) (string, string) {
	open := strings.LastIndex(value, "(")
	closeIdx := strings.LastIndex(value, ")")
	if open == -1 || closeIdx == -1 || closeIdx < open {
		return value, ""
	}
	return strings.TrimSpace(value[:open]), strings.TrimSpace(value[open+1 : closeIdx])
}

// matchesFilters is an optional hard gate on top of the tier logic. Empty watch
// lists mean "allow everything", which is the default now that tiers decide.
func (bot *ArbitrationBot) matchesFilters(arbitration *Arbitration) bool {
	// Substring match so "Survival" also catches "Dark Sector Survival".
	if len(bot.config.WatchedMissionTypes) > 0 && !matchesAny(bot.config.WatchedMissionTypes, arbitration.Type) {
		return false
	}

	if len(bot.config.WatchedEnemies) > 0 && !containsFold(bot.config.WatchedEnemies, arbitration.Enemy) {
		return false
	}

	if len(bot.config.WatchedNodes) > 0 && !matchesAny(bot.config.WatchedNodes, arbitration.FullName()) {
		return false
	}

	return true
}

// matchesAny reports whether value contains any of the patterns, ignoring case.
func matchesAny(patterns []string, value string) bool {
	lowered := strings.ToLower(value)
	for _, pattern := range patterns {
		if strings.Contains(lowered, strings.ToLower(pattern)) {
			return true
		}
	}
	return false
}

func containsFold(list []string, value string) bool {
	for _, item := range list {
		if strings.EqualFold(item, value) {
			return true
		}
	}
	return false
}

func (bot *ArbitrationBot) sendArbitrationNotification(notification *Notification) error {
	embed := bot.createArbitrationEmbed(notification)

	var content string
	if notification.Ping {
		content = strings.Join(bot.collectRolePings(notification.Subject), " ")
	}

	webhook := DiscordWebhook{
		Content:   content,
		Username:  "Arbitration Bot",
		AvatarURL: arbitrationImage,
		Embeds:    []DiscordEmbed{embed},
	}

	if bot.dryRun {
		payload, _ := json.MarshalIndent(webhook, "", "  ")
		log.Printf("🧪 Would send (%s, ping=%t):\n%s", notification.Kind, notification.Ping, payload)
		return nil
	}

	if err := bot.sendDiscordWebhook(bot.config.WebhookURL, webhook); err != nil {
		return err
	}

	wflog.RecordDelivery(1)
	log.Printf("📬 Sent arbitration notification (%s, ping=%t)", notification.Kind, notification.Ping)
	return nil
}

// collectRolePings gathers all applicable role pings for an arbitration.
func (bot *ArbitrationBot) collectRolePings(arbitration *Arbitration) []string {
	var pings []string
	seenRoles := make(map[string]bool) // Prevent duplicate pings

	add := func(roleID string) {
		if roleID == "" || seenRoles[roleID] {
			return
		}
		pings = append(pings, fmt.Sprintf("<@&%s>", roleID))
		seenRoles[roleID] = true
	}

	// 1. General arbitration role
	add(bot.config.PingRoles.General)

	// 2. Tier role
	add(bot.config.PingRoles.Tiers[bot.tierOf(arbitration)])

	// 3. Mission type role
	add(bot.config.PingRoles.MissionTypes[arbitration.Type])

	// 4. Faction role
	add(bot.config.PingRoles.Enemies[arbitration.Enemy])

	// 5. Node-specific roles
	full := strings.ToLower(arbitration.FullName())
	for nodeName, roleID := range bot.config.PingRoles.Nodes {
		if strings.Contains(full, strings.ToLower(nodeName)) {
			add(roleID)
		}
	}

	return pings
}

// createArbitrationEmbed builds a single-block embed: a header line for the
// context, the node as title, and everything else in the description. Splitting
// the same facts across many inline fields produced a cluttered grid.
func (bot *ArbitrationBot) createArbitrationEmbed(notification *Notification) DiscordEmbed {
	subject := notification.Subject
	tier := bot.tierOf(subject)

	thumbnail := vitusEssenceIcon
	if icon, ok := factionIcons[subject.Enemy]; ok {
		thumbnail = icon
	}

	var header, timing string
	switch notification.Kind {
	case "advance":
		header = fmt.Sprintf("Arbitrage TIER %s · dans %s", tierLabel(tier), hoursLabel(bot.config.AdvanceNoticeHours))
		timing = fmt.Sprintf("Démarre <t:%d:R> · <t:%d:t>", subject.Start.Unix(), subject.Start.Unix())
	case "start":
		header = fmt.Sprintf("Arbitrage TIER %s · en cours", tierLabel(tier))
		timing = fmt.Sprintf("Se termine <t:%d:R> · <t:%d:t>", subject.End.Unix(), subject.End.Unix())
	default:
		header = "Arbitrage · en cours"
		timing = fmt.Sprintf("Se termine <t:%d:R>", subject.End.Unix())
	}

	var description strings.Builder
	fmt.Fprintf(&description, "**%s** — %s\n%s", subject.Type, subject.Enemy, timing)

	if bonus := subject.darkSectorDetail(); bonus != "" {
		fmt.Fprintf(&description, "\n%s", bonus)
	}

	if notification.Kind == "advance" {
		fmt.Fprintf(&description, "\n\nEn cours : %s — %s",
			notification.Current.FullName(), notification.Current.Type)
	}

	if list := bot.formatUpcoming(notification.Upcoming); list != "" {
		label := "Prochaines missions"
		if bot.config.UpcomingDisplay == UpcomingHighTier {
			label = "Prochaines " + strings.Join(bot.config.PingTiers, "/")
		}
		fmt.Fprintf(&description, "\n\n**%s**\n%s", label, list)
	}

	return DiscordEmbed{
		Author:      &DiscordEmbedAuthor{Name: header, IconURL: vitusEssenceIcon},
		Title:       subject.TitleName(),
		Description: description.String(),
		Color:       embedColor(notification.Ping, tier),
		Thumbnail:   &DiscordEmbedImage{URL: thumbnail},
		Footer:      &DiscordEmbedFooter{Text: "Warframe · Arbitrages"},
		Timestamp:   time.Now().Format(time.RFC3339),
	}
}

// TitleName renders the node for the embed title: "Cinxia · Ceres".
func (a *Arbitration) TitleName() string {
	if a.Planet == "" {
		return a.Node
	}
	return fmt.Sprintf("%s · %s", a.Node, a.Planet)
}

func hoursLabel(hours int) string {
	if hours <= 1 {
		return "1 heure"
	}
	return fmt.Sprintf("%d heures", hours)
}

// formatUpcoming renders the upcoming list, one mission per line.
func (bot *ArbitrationBot) formatUpcoming(upcoming []*Arbitration) string {
	if len(upcoming) == 0 {
		return ""
	}

	lines := make([]string, 0, len(upcoming))
	for _, arbitration := range upcoming {
		lines = append(lines, fmt.Sprintf("`%s` **%s** (%s) · <t:%d:R>",
			tierLabel(bot.tierOf(arbitration)),
			arbitration.Node,
			planetOrUnknown(arbitration.Planet),
			arbitration.Start.Unix()))
	}

	return strings.Join(lines, "\n")
}

func planetOrUnknown(planet string) string {
	if planet == "" {
		return "Inconnue"
	}
	return planet
}

// embedColor makes importance readable at a glance: the hourly embeds recede
// into slate grey, only a ping-worthy tier gets a bright colour.
func embedColor(ping bool, tier string) int {
	if !ping {
		return 0x4F5D6E
	}
	switch tier {
	case "S":
		return 0xF1C40F
	case "A":
		return 0xE67E22
	default:
		return 0xD4AF37
	}
}

func (bot *ArbitrationBot) sendDiscordWebhook(webhookURL string, payload DiscordWebhook) error {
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
		req.Header.Set("User-Agent", "Warframe-Arbitration-Bot/1.0")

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

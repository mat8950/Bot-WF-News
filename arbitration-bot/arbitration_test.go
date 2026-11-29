package main

import (
	"testing"
	"time"
)

// newTestBot builds a bot over a small synthetic schedule so the notification
// logic can be exercised without touching the network.
//
// slot 0: 10:00 SolNode1  Tikal (Earth)    untiered
// slot 1: 11:00 SolNode2  Cinxia (Ceres)   S
// slot 2: 12:00 SolNode3  Hydron (Sedna)   A
// slot 3: 13:00 SolNode4  Ose (Europa)     B
// slot 4: 14:00 SolNode5  Proteus (Neptune) D
func newTestBot(t *testing.T) *ArbitrationBot {
	t.Helper()

	base := time.Date(2026, 8, 19, 10, 0, 0, 0, time.UTC).Unix()

	config := &Config{
		PollInterval:       60,
		Tiers:              defaultTiers,
		PingTiers:          []string{"S", "A"},
		AdvanceNoticeHours: 1,
		PingOnStart:        true,
		QuietMode:          QuietBTierOnly,
		UpcomingDisplay:    UpcomingHighTier,
		UpcomingCount:      3,
	}

	return &ArbitrationBot{
		config: config,
		schedule: []ScheduleEntry{
			{base, "SolNode1"},
			{base + 3600, "SolNode2"},
			{base + 7200, "SolNode3"},
			{base + 10800, "SolNode4"},
			{base + 14400, "SolNode5"},
		},
		solNodes: map[string]SolNode{
			"SolNode1": {"Tikal (Earth)", "Infested", "Dark Sector Excavation"},
			"SolNode2": {"Cinxia (Ceres)", "Grineer", "Interception"},
			"SolNode3": {"Hydron (Sedna)", "Grineer", "Defense"},
			"SolNode4": {"Ose (Europa)", "Corpus", "Interception"},
			"SolNode5": {"Proteus (Neptune)", "Corpus", "Defense"},
		},
		tierByNode:       tierIndex(config.Tiers),
		seenArbitrations: map[string]bool{},
		dryRun:           true,
	}
}

func (bot *ArbitrationBot) slotStart(i int) time.Time {
	return time.Unix(bot.schedule[i].Start, 0)
}

func TestSplitNodeName(t *testing.T) {
	cases := []struct{ in, node, planet string }{
		{"Ose (Europa)", "Ose", "Europa"},
		{"Tuvul Commons (Zariman)", "Tuvul Commons", "Zariman"},
		{"Stöfler (Lua)", "Stöfler", "Lua"},
		{"NoParens", "NoParens", ""},
		{"Weird (", "Weird (", ""},
	}
	for _, c := range cases {
		node, planet := splitNodeName(c.in)
		if node != c.node || planet != c.planet {
			t.Errorf("splitNodeName(%q) = (%q, %q), want (%q, %q)", c.in, node, planet, c.node, c.planet)
		}
	}
}

// Tier lookup must be exact: a substring match would make "Io" swallow "Odin".
func TestTierLookupIsExact(t *testing.T) {
	bot := newTestBot(t)

	cases := []struct {
		node string
		want string
	}{
		{"Cinxia", "S"},
		{"Hydron", "A"},
		{"Ose", "B"},
		{"Io", "C"},
		{"Odin", "A"}, // must not be matched by the "Io" C-tier entry
		{"Proteus", "D"},
		{"Stöfler", "D"},
		{"cinxia", "S"},  // case-insensitive
		{"Terrorem", ""}, // unranked
	}
	for _, c := range cases {
		got := bot.tierOf(&Arbitration{Node: c.node})
		if got != c.want {
			t.Errorf("tierOf(%q) = %q, want %q", c.node, got, c.want)
		}
	}
}

func TestIsPingTier(t *testing.T) {
	bot := newTestBot(t)
	for tier, want := range map[string]bool{"S": true, "A": true, "B": false, "D": false, "": false} {
		if got := bot.isPingTier(tier); got != want {
			t.Errorf("isPingTier(%q) = %v, want %v", tier, got, want)
		}
	}
}

func TestMatchesAnyIsSubstring(t *testing.T) {
	// Substring is deliberate here: "Survival" must catch "Dark Sector Survival".
	if !matchesAny([]string{"Survival"}, "Dark Sector Survival") {
		t.Error(`matchesAny(["Survival"], "Dark Sector Survival") = false, want true`)
	}
	if !matchesAny([]string{"survival"}, "Survival") {
		t.Error("matchesAny must be case-insensitive")
	}
	if matchesAny([]string{"Defense"}, "Survival") {
		t.Error("unrelated type matched")
	}
}

func TestParseSchedule(t *testing.T) {
	body := []byte("1787086800,SolNode211\n1787083200,ClanNode3\n\nbroken line\nnotanumber,SolNode1\n")
	entries, err := parseSchedule(body)
	if err != nil {
		t.Fatalf("parseSchedule: %v", err)
	}
	if len(entries) != 2 {
		t.Fatalf("got %d entries, want 2 (malformed lines skipped)", len(entries))
	}
	if entries[0].Start >= entries[1].Start {
		t.Errorf("entries not sorted ascending: %v", entries)
	}
	if _, err := parseSchedule([]byte("")); err == nil {
		t.Error("empty schedule should be an error")
	}
}

func TestCurrentArbitration(t *testing.T) {
	bot := newTestBot(t)
	start := bot.slotStart(0)

	// Inside the first slot.
	got := bot.currentArbitration(start.Add(30 * time.Minute))
	if got == nil || got.Node != "Tikal" {
		t.Fatalf("mid-slot lookup = %v, want Tikal", got)
	}
	if !got.End.Equal(bot.slotStart(1)) {
		t.Errorf("slot end = %v, want %v", got.End, bot.slotStart(1))
	}

	// Exactly on a boundary belongs to the new slot.
	got = bot.currentArbitration(bot.slotStart(1))
	if got == nil || got.Node != "Cinxia" {
		t.Fatalf("boundary lookup = %v, want Cinxia", got)
	}

	// Before the schedule starts.
	if got := bot.currentArbitration(start.Add(-time.Hour)); got != nil {
		t.Errorf("pre-schedule lookup = %v, want nil", got)
	}

	// The final slot is assumed to last one hour, then nothing.
	last := bot.slotStart(4)
	if got := bot.currentArbitration(last.Add(30 * time.Minute)); got == nil {
		t.Error("last slot should still be active 30min in")
	}
	if got := bot.currentArbitration(last.Add(2 * time.Hour)); got != nil {
		t.Errorf("past the last slot = %v, want nil", got)
	}
}

func TestDecideNotification(t *testing.T) {
	cases := []struct {
		name     string
		slot     int
		wantKind string // "" means no message
		wantPing bool
		subject  string
	}{
		{"untiered now, S next hour -> advance", 0, "advance", true, "Cinxia"},
		{"S live -> start beats advance", 1, "start", true, "Cinxia"},
		{"A live -> start", 2, "start", true, "Hydron"},
		{"B live, D next -> pingless quiet", 3, "quiet", false, "Ose"},
		{"D live, nothing next -> silence", 4, "", false, ""},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			bot := newTestBot(t)
			current := bot.currentArbitration(bot.slotStart(c.slot).Add(time.Minute))
			if current == nil {
				t.Fatal("no current arbitration")
			}

			got := bot.decideNotification(current)
			if c.wantKind == "" {
				if got != nil {
					t.Fatalf("got %s notification, want silence", got.Kind)
				}
				return
			}
			if got == nil {
				t.Fatalf("got silence, want %s", c.wantKind)
			}
			if got.Kind != c.wantKind {
				t.Errorf("kind = %q, want %q", got.Kind, c.wantKind)
			}
			if got.Ping != c.wantPing {
				t.Errorf("ping = %v, want %v", got.Ping, c.wantPing)
			}
			if got.Subject.Node != c.subject {
				t.Errorf("subject = %q, want %q", got.Subject.Node, c.subject)
			}
		})
	}
}

func TestQuietModeSilentAllPostsEveryHour(t *testing.T) {
	bot := newTestBot(t)
	bot.config.QuietMode = QuietSilentAll

	current := bot.currentArbitration(bot.slotStart(4).Add(time.Minute)) // D tier, nothing next
	got := bot.decideNotification(current)
	if got == nil || got.Kind != "quiet" || got.Ping {
		t.Fatalf("silent_all should post a pingless embed, got %v", got)
	}
}

func TestQuietModeNoneStaysSilent(t *testing.T) {
	bot := newTestBot(t)
	bot.config.QuietMode = QuietNone

	current := bot.currentArbitration(bot.slotStart(3).Add(time.Minute)) // B tier
	if got := bot.decideNotification(current); got != nil {
		t.Fatalf("quiet_mode=none should stay silent, got %s", got.Kind)
	}
}

func TestPingOnStartDisabledFallsBackToAdvance(t *testing.T) {
	bot := newTestBot(t)
	bot.config.PingOnStart = false

	// S is live and A starts next hour: without ping_on_start the advance rule wins.
	current := bot.currentArbitration(bot.slotStart(1).Add(time.Minute))
	got := bot.decideNotification(current)
	if got == nil || got.Kind != "advance" || got.Subject.Node != "Hydron" {
		t.Fatalf("want advance notice for Hydron, got %v", got)
	}
}

func TestUpcomingHighTierOnlyListsPingTiers(t *testing.T) {
	bot := newTestBot(t)

	upcoming := bot.upcomingFrom(0)
	if len(upcoming) != 2 {
		t.Fatalf("got %d upcoming, want 2 (Cinxia + Hydron)", len(upcoming))
	}
	for _, a := range upcoming {
		if !bot.isPingTier(bot.tierOf(a)) {
			t.Errorf("high_tier list contains %s (tier %q)", a.Node, bot.tierOf(a))
		}
	}
}

func TestUpcomingAllRespectsCount(t *testing.T) {
	bot := newTestBot(t)
	bot.config.UpcomingDisplay = UpcomingAll
	bot.config.UpcomingCount = 2

	if got := len(bot.upcomingFrom(0)); got != 2 {
		t.Errorf("got %d upcoming, want 2", got)
	}

	// Running off the end of the schedule must not panic or pad with nils.
	for _, a := range bot.upcomingFrom(4) {
		if a == nil {
			t.Fatal("nil entry in upcoming list")
		}
	}
}

func TestUpcomingNoneAndZeroCount(t *testing.T) {
	bot := newTestBot(t)
	bot.config.UpcomingDisplay = UpcomingNone
	if got := bot.upcomingFrom(0); got != nil {
		t.Errorf("upcoming_display=none returned %d entries", len(got))
	}

	bot = newTestBot(t)
	bot.config.UpcomingCount = 0
	if got := bot.upcomingFrom(0); got != nil {
		t.Errorf("upcoming_count=0 returned %d entries", len(got))
	}
}

func TestConfigValidate(t *testing.T) {
	valid := func() *Config {
		return &Config{
			PollInterval:       60,
			QuietMode:          QuietBTierOnly,
			UpcomingDisplay:    UpcomingHighTier,
			AdvanceNoticeHours: 1,
			UpcomingCount:      3,
		}
	}

	if err := valid().validate(); err != nil {
		t.Fatalf("valid config rejected: %v", err)
	}

	bad := map[string]func(*Config){
		"unknown quiet_mode":       func(c *Config) { c.QuietMode = "sometimes" },
		"unknown upcoming_display": func(c *Config) { c.UpcomingDisplay = "maybe" },
		"zero poll_interval":       func(c *Config) { c.PollInterval = 0 },
		"negative advance":         func(c *Config) { c.AdvanceNoticeHours = -1 },
		"negative count":           func(c *Config) { c.UpcomingCount = -1 },
	}
	for name, mutate := range bad {
		c := valid()
		mutate(c)
		if err := c.validate(); err == nil {
			t.Errorf("%s: expected an error, got nil", name)
		}
	}
}

func TestArbitrationKeyIsPrunable(t *testing.T) {
	// saveSeenData prunes by parsing the timestamp prefix out of the key, so the
	// key format and that parsing must stay in sync.
	a := &Arbitration{NodeKey: "SolNode211", Start: time.Unix(1787086800, 0)}
	if got, want := a.Key(), "1787086800-SolNode211"; got != want {
		t.Fatalf("Key() = %q, want %q", got, want)
	}
}

func TestFullName(t *testing.T) {
	if got := (&Arbitration{Node: "Ose", Planet: "Europa"}).FullName(); got != "Ose (Europa)" {
		t.Errorf("FullName = %q", got)
	}
	if got := (&Arbitration{Node: "Ose"}).FullName(); got != "Ose" {
		t.Errorf("FullName without planet = %q", got)
	}
}

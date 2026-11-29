package main

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

// Real shape observed on /pc/voidTrader on 2026-08-20: a visit announced two
// days ahead, lasting 48h, with an inventory that stays empty until arrival.
func newTestTrader() *VoidTrader {
	return &VoidTrader{
		ID:         "visit-1",
		Character:  "Baro Ki'Teer",
		Location:   "Orcus Relay (Pluto)",
		Activation: "2026-08-21T13:00:00.000Z",
		Expiry:     "2026-08-23T13:00:00.000Z",
	}
}

func newTestBot() *VoidTraderBot {
	return &VoidTraderBot{
		config: &Config{
			PollInterval:       1800,
			AdvanceNoticeHours: 24,
			NotifyOnArrival:    true,
		},
		seenEvents: map[string]bool{},
		dryRun:     true,
	}
}

func at(t *testing.T, value string) time.Time {
	t.Helper()
	parsed, err := time.Parse(time.RFC3339, value)
	if err != nil {
		t.Fatalf("bad test timestamp %q: %v", value, err)
	}
	return parsed
}

func TestDecideNotification(t *testing.T) {
	cases := []struct {
		name string
		now  string
		want string // "" means silence
	}{
		{"bien avant la fenetre de preavis", "2026-08-19T00:00:00Z", ""},
		{"juste hors fenetre (24h05 avant)", "2026-08-20T12:55:00Z", ""},
		{"dans la fenetre (1h avant)", "2026-08-21T12:00:00Z", "advance"},
		{"exactement a l'arrivee", "2026-08-21T13:00:00Z", "arrival"},
		{"pendant la visite", "2026-08-22T00:00:00Z", "arrival"},
		{"exactement a l'expiration", "2026-08-23T13:00:00Z", ""},
		{"apres son depart", "2026-08-24T00:00:00Z", ""},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := newTestBot().decideNotification(newTestTrader(), at(t, c.now))
			if c.want == "" {
				if got != nil {
					t.Fatalf("got %s, want silence", got.Kind)
				}
				return
			}
			if got == nil {
				t.Fatalf("got silence, want %s", c.want)
			}
			if got.Kind != c.want {
				t.Errorf("kind = %q, want %q", got.Kind, c.want)
			}
		})
	}
}

// Each event must fire once: the dedup key is what guarantees it.
func TestNotificationKeysAreDistinctAndStable(t *testing.T) {
	bot := newTestBot()
	trader := newTestTrader()

	advance := bot.decideNotification(trader, at(t, "2026-08-21T12:00:00Z"))
	arrival := bot.decideNotification(trader, at(t, "2026-08-22T00:00:00Z"))

	if advance.Key == arrival.Key {
		t.Fatal("advance and arrival share a dedup key: one would swallow the other")
	}
	for _, n := range []*Notification{advance, arrival} {
		if !strings.HasPrefix(n.Key, trader.ID) {
			t.Errorf("key %q is not scoped to the visit id", n.Key)
		}
	}

	// Same input, same key: a restart must not re-notify.
	again := bot.decideNotification(trader, at(t, "2026-08-21T12:30:00Z"))
	if again.Key != advance.Key {
		t.Errorf("key changed between polls: %q then %q", advance.Key, again.Key)
	}
}

// Baro's id never changes between visits: both sources publish
// 5d1e07a0a38e4a4fdd7cefca for every one of them (checked 2026-11-29). Keyed on
// the id alone, the visit announced on 2026-08-21 swallowed every later visit
// and the bot stayed silent for three months. Starts from the exact state file
// found on the VPS.
func TestEveryVisitIsAnnouncedDespiteAConstantID(t *testing.T) {
	const realID = "5d1e07a0a38e4a4fdd7cefca"

	bot := newTestBot()
	bot.seenEvents = map[string]bool{realID + "-advance": true, realID + "-arrival": true}

	visits := []struct{ start, end, during string }{
		{"2026-11-27T14:00:00.000Z", "2026-11-29T14:00:00.000Z", "2026-11-28T00:00:00Z"},
		{"2026-12-11T14:00:00.000Z", "2026-12-13T14:00:00.000Z", "2026-12-12T00:00:00Z"},
	}

	for _, v := range visits {
		trader := &VoidTrader{ID: realID, Character: "Baro Ki'Teer", Activation: v.start, Expiry: v.end}
		now := at(t, v.during)
		bot.now = func() time.Time { return now }

		bot.process(trader)

		n := bot.decideNotification(trader, now)
		if n == nil || !bot.seenEvents[n.Key] {
			t.Fatalf("visit of %s was not announced (state: %v)", v.start, bot.seenEvents)
		}
		// One visit at a time: the state must not keep older visits around,
		// nor the keys of the old id-only format.
		if len(bot.seenEvents) != 1 {
			t.Errorf("after the visit of %s the state holds %v, want only %q", v.start, bot.seenEvents, n.Key)
		}
	}
}

// The same visit seen from both sources must produce the same key, or a
// switch to the fallback during a visit would announce it twice.
func TestVisitKeyIgnoresTimestampFormatting(t *testing.T) {
	bot := newTestBot()
	now := at(t, "2026-11-28T00:00:00Z")

	a := bot.decideNotification(&VoidTrader{ID: "x", Activation: "2026-11-27T14:00:00.000Z", Expiry: "2026-11-29T14:00:00.000Z"}, now)
	b := bot.decideNotification(&VoidTrader{ID: "x", Activation: "2026-11-27T14:00:00Z", Expiry: "2026-11-29T14:00:00Z"}, now)
	if a == nil || b == nil || a.Key != b.Key {
		t.Fatalf("same visit, different keys: %+v / %+v", a, b)
	}
}

func TestNotifyOnArrivalDisabled(t *testing.T) {
	bot := newTestBot()
	bot.config.NotifyOnArrival = false

	if got := bot.decideNotification(newTestTrader(), at(t, "2026-08-22T00:00:00Z")); got != nil {
		t.Fatalf("got %s, want silence when notify_on_arrival is false", got.Kind)
	}
}

func TestAdvanceNoticeDisabled(t *testing.T) {
	bot := newTestBot()
	bot.config.AdvanceNoticeHours = 0

	if got := bot.decideNotification(newTestTrader(), at(t, "2026-08-21T12:00:00Z")); got != nil {
		t.Fatalf("got %s, want silence when advance_notice_hours is 0", got.Kind)
	}
}

// A malformed payload must produce silence, never a bogus announcement.
func TestUnparseableDatesStaySilent(t *testing.T) {
	bot := newTestBot()
	now := at(t, "2026-08-22T00:00:00Z")

	for _, trader := range []*VoidTrader{
		{ID: "x", Activation: "", Expiry: ""},
		{ID: "x", Activation: "not-a-date", Expiry: "2026-08-23T13:00:00.000Z"},
		{ID: "x", Activation: "2026-08-21T13:00:00.000Z", Expiry: "garbage"},
		{ID: "", Activation: "2026-08-21T13:00:00.000Z", Expiry: "2026-08-23T13:00:00.000Z"},
		nil,
	} {
		if got := bot.decideNotification(trader, now); got != nil {
			t.Errorf("got %s for %+v, want silence", got.Kind, trader)
		}
	}
}

func TestFormatInventorySortsByDucats(t *testing.T) {
	items := []VoidTraderItem{
		{Item: "Primed Flow", Ducats: 400, Credits: 250000},
		{Item: "Sands of Inaros", Ducats: 100, Credits: 25000},
		{Item: "Primed Continuity", Ducats: 350, Credits: 200000},
	}

	out := formatInventory(items)
	iCheap := strings.Index(out, "Sands of Inaros")
	iMid := strings.Index(out, "Primed Continuity")
	iDear := strings.Index(out, "Primed Flow")

	if iCheap == -1 || iMid == -1 || iDear == -1 {
		t.Fatalf("an item is missing from the render:\n%s", out)
	}
	if !(iCheap < iMid && iMid < iDear) {
		t.Errorf("not sorted cheapest-first:\n%s", out)
	}
	if strings.Count(out, "\n") != len(items)-1 {
		t.Errorf("expected one line per item, got:\n%s", out)
	}
}

// Discord rejects a description over 4096 chars, so a huge stock must be cut
// and the cut must be announced rather than silently dropping items.
func TestFormatInventoryTruncatesAndSaysSo(t *testing.T) {
	items := make([]VoidTraderItem, maxInventoryLines+7)
	for i := range items {
		items[i] = VoidTraderItem{Item: fmt.Sprintf("Item %02d", i), Ducats: float64(i * 10)}
	}

	out := formatInventory(items)
	if lines := strings.Count(out, "\n") + 1; lines > maxInventoryLines+1 {
		t.Errorf("got %d lines, want at most %d + the truncation notice", lines, maxInventoryLines)
	}
	if !strings.Contains(out, "7 autres") {
		t.Errorf("truncation not reported to the reader:\n%s", out[len(out)-120:])
	}
	if len(out) > 4000 {
		t.Errorf("render is %d chars, too close to Discord's 4096 limit", len(out))
	}
}

func TestFormatInventoryEmpty(t *testing.T) {
	if out := formatInventory(nil); out != "" {
		t.Errorf("expected empty string for no inventory, got %q", out)
	}
}

// The embed must never render an empty title or header, whatever the API omits.
func TestEmbedDegradesGracefully(t *testing.T) {
	bot := newTestBot()
	trader := &VoidTrader{
		ID:         "visit-2",
		Activation: "2026-08-21T13:00:00.000Z",
		Expiry:     "2026-08-23T13:00:00.000Z",
		// Character and Location deliberately absent.
	}

	n := bot.decideNotification(trader, at(t, "2026-08-22T00:00:00Z"))
	if n == nil {
		t.Fatal("expected an arrival notification")
	}

	embed := bot.createEmbed(n)
	if embed.Title == "" || embed.Author == nil || embed.Author.Name == "" {
		t.Errorf("embed has an empty title or header: %+v", embed)
	}
	if embed.Description == "" {
		t.Error("embed has an empty description")
	}
}

func TestConfigValidate(t *testing.T) {
	valid := func() *Config { return &Config{PollInterval: 1800, AdvanceNoticeHours: 24} }

	if err := valid().validate(); err != nil {
		t.Fatalf("valid config rejected: %v", err)
	}

	for name, mutate := range map[string]func(*Config){
		"poll_interval nul":     func(c *Config) { c.PollInterval = 0 },
		"poll_interval negatif": func(c *Config) { c.PollInterval = -1 },
		"preavis negatif":       func(c *Config) { c.AdvanceNoticeHours = -1 },
	} {
		c := valid()
		mutate(c)
		if err := c.validate(); err == nil {
			t.Errorf("%s: expected an error, got nil", name)
		}
	}
}

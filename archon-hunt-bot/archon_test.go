package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"sync/atomic"
	"testing"
	"time"
)

// fakeWebhook answers with the given statuses in turn (204 once exhausted)
// and counts the messages received.
func fakeWebhook(t *testing.T, statuses ...int) (*httptest.Server, *int32) {
	t.Helper()
	var calls int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := int(atomic.AddInt32(&calls, 1))
		if n <= len(statuses) {
			w.WriteHeader(statuses[n-1])
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(srv.Close)
	return srv, &calls
}

// inTempDir runs the test from an empty directory: process() persists its
// state in the working directory and must not touch the real one.
func inTempDir(t *testing.T) {
	t.Helper()
	orig, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(t.TempDir()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chdir(orig) })
}

func testArchonBot(srv *httptest.Server) *ArchonHuntBot {
	return &ArchonHuntBot{
		config:     &Config{WebhookURL: srv.URL, ArchonRoles: map[string]string{}},
		httpClient: srv.Client(),
	}
}

// Real hunt of the week of 2026-11-23 (LiteSorties id, Boreal).
func huntOfNov23() *ArchonHunt {
	return &ArchonHunt{
		ID: "6b037e7e26fb9a9750b1c4d8", Boss: "Archon Boreal",
		Activation: "2026-11-23T00:00:00.000Z", Expiry: "2026-11-30T00:00:00.000Z",
	}
}

func huntOfNov30() *ArchonHunt {
	return &ArchonHunt{
		ID: "next-week", Boss: "Archon Nira",
		Activation: "2026-11-30T00:00:00.000Z", Expiry: "2026-12-07T00:00:00.000Z",
	}
}

// A hunt is announced once, whatever the number of hourly checks.
func TestHuntAnnouncedOnce(t *testing.T) {
	inTempDir(t)
	srv, calls := fakeWebhook(t)
	bot := testArchonBot(srv)

	for _, h := range []string{"00:20", "01:20", "02:20", "23:20"} {
		now, _ := time.Parse(time.RFC3339, "2026-11-23T"+h+":00Z")
		bot.process(huntOfNov23(), now)
	}
	if *calls != 1 {
		t.Errorf("%d messages sent over four checks, want exactly 1", *calls)
	}
}

// The old bot checked once every 24 h and only on Mondays: one failure on the
// Monday check lost the whole week. A failed delivery must be retried at the
// next check, even if that check is no longer on Monday.
func TestFailedDeliveryIsRetriedNextCheck(t *testing.T) {
	inTempDir(t)
	srv, calls := fakeWebhook(t, http.StatusInternalServerError)
	bot := testArchonBot(srv)

	monday, _ := time.Parse(time.RFC3339, "2026-11-23T23:30:00Z")
	bot.process(huntOfNov23(), monday)
	if bot.lastHuntID != "" {
		t.Fatal("a failed delivery must not mark the hunt as announced")
	}

	tuesday, _ := time.Parse(time.RFC3339, "2026-11-24T00:30:00Z")
	bot.process(huntOfNov23(), tuesday)
	if *calls != 2 || bot.lastHuntID != huntOfNov23().ID {
		t.Errorf("not retried after the failure: %d calls, lastHuntID=%q", *calls, bot.lastHuntID)
	}
}

// The VPS state file only held the day of the year of the last post
// ({"last_archon_day":327} on 2026-11-29). The first start after the upgrade
// must recognise the hunt it belongs to and stay silent, then announce the
// next one at the reset.
func TestFormerStateIsMigratedWithoutRepost(t *testing.T) {
	inTempDir(t)
	srv, calls := fakeWebhook(t)
	bot := testArchonBot(srv)
	bot.lastArchonDay = 327

	sunday, _ := time.Parse(time.RFC3339, "2026-11-29T18:00:00Z")
	bot.process(huntOfNov23(), sunday)
	if *calls != 0 {
		t.Fatalf("the hunt of Nov 23, already announced, was reposted")
	}
	if bot.lastHuntID != huntOfNov23().ID {
		t.Fatalf("migration did not record the hunt id: %q", bot.lastHuntID)
	}

	// The saved state is in the new format and survives a restart.
	restarted := testArchonBot(srv)
	restarted.loadSeenData()
	if restarted.lastHuntID != huntOfNov23().ID || restarted.lastArchonDay != 0 {
		t.Errorf("state after restart: id=%q day=%d", restarted.lastHuntID, restarted.lastArchonDay)
	}

	reset, _ := time.Parse(time.RFC3339, "2026-11-30T00:20:00Z")
	restarted.process(huntOfNov30(), reset)
	if *calls != 1 {
		t.Errorf("the new hunt was not announced at the reset (%d calls)", *calls)
	}
}

// Outside its window a hunt is never announced, even if never seen.
func TestInactiveHuntIsNotAnnounced(t *testing.T) {
	inTempDir(t)
	srv, calls := fakeWebhook(t)
	bot := testArchonBot(srv)

	for _, at := range []string{"2026-11-22T23:59:00Z", "2026-11-30T00:00:00Z"} {
		now, _ := time.Parse(time.RFC3339, at)
		bot.process(huntOfNov23(), now)
	}
	bot.process(nil, time.Now())
	if *calls != 0 {
		t.Errorf("%d messages for an inactive or missing hunt", *calls)
	}
}

// The public API dropped the "active" field, so the window is derived from
// activation/expiry. These are the real values the endpoint returned on
// 2026-08-18.
func TestIsActive(t *testing.T) {
	hunt := &ArchonHunt{
		Activation: "2026-08-17T00:00:00.000Z",
		Expiry:     "2026-08-24T00:00:00.000Z",
	}

	cases := []struct {
		name string
		now  time.Time
		want bool
	}{
		{"mid-window", time.Date(2026, 8, 19, 12, 0, 0, 0, time.UTC), true},
		{"exactly at activation", time.Date(2026, 8, 17, 0, 0, 0, 0, time.UTC), true},
		{"one second before activation", time.Date(2026, 8, 16, 23, 59, 59, 0, time.UTC), false},
		{"exactly at expiry", time.Date(2026, 8, 24, 0, 0, 0, 0, time.UTC), false},
		{"after expiry", time.Date(2026, 8, 25, 0, 0, 0, 0, time.UTC), false},
	}
	for _, c := range cases {
		if got := hunt.IsActive(c.now); got != c.want {
			t.Errorf("%s: IsActive = %v, want %v", c.name, got, c.want)
		}
	}
}

// A hunt whose timestamps cannot be parsed must not be treated as active,
// otherwise a malformed payload would trigger a bogus weekly announcement.
func TestIsActiveRejectsUnparseableDates(t *testing.T) {
	now := time.Date(2026, 8, 19, 12, 0, 0, 0, time.UTC)
	for _, hunt := range []*ArchonHunt{
		{Activation: "", Expiry: ""},
		{Activation: "not-a-date", Expiry: "2026-08-24T00:00:00.000Z"},
		{Activation: "2026-08-17T00:00:00.000Z", Expiry: "garbage"},
	} {
		if hunt.IsActive(now) {
			t.Errorf("IsActive = true for %+v, want false", hunt)
		}
	}
}

// The API now prefixes the boss with "Archon", which broke role keys, avatars
// and shard lookups until BossName normalised it.
func TestBossName(t *testing.T) {
	cases := map[string]string{
		"Archon Amar":   "Amar",
		"Archon Boreal": "Boreal",
		"Archon Nira":   "Nira",
		"Amar":          "Amar", // older payload shape still works
		"  Archon Nira": "Nira",
	}
	for in, want := range cases {
		if got := (&ArchonHunt{Boss: in}).BossName(); got != want {
			t.Errorf("BossName(%q) = %q, want %q", in, got, want)
		}
	}
}

// Every avatar and shard URL is looked up by the normalised boss name.
func TestBossAssetsResolveForEveryBoss(t *testing.T) {
	bot := &ArchonHuntBot{}

	for _, boss := range []string{"Boreal", "Nira", "Amar"} {
		avatar := bot.getArchonAvatarURL(boss)
		if avatar == archonShardFallback {
			t.Errorf("%s: avatar fell back to the generic shard icon", boss)
		}

		name, image := bot.getArchonCrystal(boss)
		if name == "Éclat inconnu" || image == "" {
			t.Errorf("%s: shard lookup failed (%q, %q)", boss, name, image)
		}
	}

	// An unknown boss must degrade gracefully rather than emit an empty URL,
	// which Discord rejects.
	name, image := bot.getArchonCrystal("Unknown")
	if image == "" {
		t.Errorf("unknown boss produced an empty image URL (name=%q)", name)
	}
}

// Guards against the prefixed boss name silently missing its role again.
func TestBossRoleKeyMatchesConfig(t *testing.T) {
	configuredKeys := map[string]bool{
		"archon_general": true,
		"archon_boreal":  true,
		"archon_nira":    true,
		"archon_amar":    true,
	}

	for _, raw := range []string{"Archon Boreal", "Archon Nira", "Archon Amar"} {
		boss := (&ArchonHunt{Boss: raw}).BossName()
		key := "archon_" + lower(boss)
		if !configuredKeys[key] {
			t.Errorf("boss %q produced role key %q, absent from archon_roles", raw, key)
		}
	}
}

func lower(s string) string {
	out := []rune(s)
	for i, r := range out {
		if r >= 'A' && r <= 'Z' {
			out[i] = r + 32
		}
	}
	return string(out)
}

package main

import (
	"strings"
	"testing"
)

// Real payload shape observed on /pc/sortie on 2026-08-20.
func newTestSortie() *Sortie {
	return &Sortie{
		ID:         "sortie-1",
		Activation: "2026-08-19T16:00:00.000Z",
		Expiry:     "2026-08-20T16:00:00.000Z",
		Boss:       "Corrupted Vor",
		Faction:    "Corrupted",
		FactionKey: "Corrupted",
		RewardPool: "Sortie Rewards",
		Variants: []SortieVariant{
			{MissionType: "Defense", Modifier: "Eximus Stronghold", Node: "Tiwaz (Void)"},
			{MissionType: "Mobile Defense", Modifier: "Augmented Enemy Armor", Node: "Mot (Void)"},
			{MissionType: "Extermination", Modifier: "Environmental Hazard", Node: "Aten (Void)"},
		},
	}
}

func newTestBot() *SortieBot {
	return &SortieBot{config: &Config{PollInterval: 3600}, dryRun: true}
}

// The three missions are the whole point of the message: none may be dropped.
func TestEmbedRendersEveryVariant(t *testing.T) {
	sortie := newTestSortie()
	embed := newTestBot().createSortieEmbed(sortie)

	if embed.Title != sortie.Boss {
		t.Errorf("title = %q, want the boss %q", embed.Title, sortie.Boss)
	}
	if !strings.Contains(embed.Author.Name, sortie.Faction) {
		t.Errorf("header %q omits the faction", embed.Author.Name)
	}

	for _, v := range sortie.Variants {
		if !strings.Contains(embed.Description, v.Node) {
			t.Errorf("node %q missing from the description", v.Node)
		}
		if !strings.Contains(embed.Description, v.MissionType) {
			t.Errorf("mission type %q missing", v.MissionType)
		}
		if !strings.Contains(embed.Description, v.Modifier) {
			t.Errorf("modifier %q missing", v.Modifier)
		}
	}

	// Discord rejects a description over 4096 characters.
	if len(embed.Description) > 4096 {
		t.Errorf("description is %d chars, over Discord's limit", len(embed.Description))
	}
}

// A partial payload must still render something usable, never an empty embed.
func TestEmbedDegradesGracefully(t *testing.T) {
	embed := newTestBot().createSortieEmbed(&Sortie{
		ID:       "sortie-2",
		Expiry:   "garbage",
		Variants: []SortieVariant{{MissionType: "Survival", Node: "Mot (Void)"}},
	})

	if embed.Title == "" {
		t.Error("empty title")
	}
	if embed.Author == nil || embed.Author.Name == "" {
		t.Error("empty header")
	}
	if !strings.Contains(embed.Description, "Mot (Void)") {
		t.Errorf("the mission vanished: %q", embed.Description)
	}
	// An unparseable expiry must not emit a broken Discord timestamp.
	if strings.Contains(embed.Description, "<t:") {
		t.Errorf("a timestamp was rendered from an unparseable date: %q", embed.Description)
	}
}

func TestFactionColorIsDistinct(t *testing.T) {
	seen := map[int]string{}
	for _, f := range []string{"Grineer", "Corpus", "Infested", "Corrupted"} {
		c := factionColor(f)
		if other, dup := seen[c]; dup {
			t.Errorf("%s and %s share colour #%06X", f, other, c)
		}
		seen[c] = f
	}
	if factionColor("Inconnue") == 0 {
		t.Error("unknown faction must still get a visible colour, not black")
	}
}

func TestCollectRolePingsDeduplicates(t *testing.T) {
	bot := newTestBot()
	bot.config.PingRoles = PingRoles{
		General:  "111",
		Factions: map[string]string{"Corrupted": "222"},
	}

	pings := bot.collectRolePings(newTestSortie())
	if len(pings) != 2 {
		t.Fatalf("got %d pings, want 2: %v", len(pings), pings)
	}

	// Same role in both slots must be mentioned once.
	bot.config.PingRoles.Factions["Corrupted"] = "111"
	if pings := bot.collectRolePings(newTestSortie()); len(pings) != 1 {
		t.Errorf("duplicate role mentioned twice: %v", pings)
	}

	// No role configured means no mention at all, not an empty mention.
	bot.config.PingRoles = PingRoles{}
	if pings := bot.collectRolePings(newTestSortie()); len(pings) != 0 {
		t.Errorf("expected no ping, got %v", pings)
	}
}

// /pc/sortie publie « Infestation » (releve le 2026-11-29, boss Lephantis) :
// sans traduction, le role, l'icone et la couleur « Infested » ne matchaient
// jamais.
func TestInfestationDevientInfested(t *testing.T) {
	sortie := newTestSortie()
	sortie.Boss, sortie.Faction = "Lephantis", canonicalFaction("Infestation")

	bot := newTestBot()
	bot.config.PingRoles = PingRoles{Factions: map[string]string{"Infested": "333"}}

	if pings := bot.collectRolePings(sortie); len(pings) != 1 || pings[0] != "<@&333>" {
		t.Errorf("role Infested non mentionne: %v", pings)
	}
	embed := bot.createSortieEmbed(sortie)
	if embed.Thumbnail == nil || embed.Thumbnail.URL != factionIcons["Infested"] {
		t.Errorf("icone Infested absente: %+v", embed.Thumbnail)
	}
	if embed.Color != factionColor("Infested") {
		t.Errorf("couleur #%06X, attendu celle d'Infested", embed.Color)
	}

	for _, f := range []string{"Grineer", "Corpus", "Corrupted", "", "Narmer"} {
		if got := canonicalFaction(f); got != f {
			t.Errorf("canonicalFaction(%q) = %q, doit rester inchange", f, got)
		}
	}
}

func TestPingRolesAny(t *testing.T) {
	cases := map[bool]PingRoles{
		false: {Factions: map[string]string{"Grineer": ""}},
		true:  {General: "1"},
	}
	for want, roles := range cases {
		if got := roles.any(); got != want {
			t.Errorf("any() = %v for %+v, want %v", got, roles, want)
		}
	}
	if !(PingRoles{Factions: map[string]string{"Grineer": "9"}}).any() {
		t.Error("a faction role alone should count as configured")
	}
}

func TestConfigValidate(t *testing.T) {
	if err := (&Config{PollInterval: 3600}).validate(); err != nil {
		t.Fatalf("valid config rejected: %v", err)
	}
	for _, bad := range []int{0, -1} {
		if err := (&Config{PollInterval: bad}).validate(); err == nil {
			t.Errorf("poll_interval=%d accepted, would panic time.NewTicker", bad)
		}
	}
}

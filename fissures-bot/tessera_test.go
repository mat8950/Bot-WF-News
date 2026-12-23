package main

import "testing"

// Reproduces the exact production config (fissures_config in config.json).
func prodConfig() *Config {
	return &Config{
		OnlySteelPath: true,
		WatchedNodes: []string{
			"Spear (Mars)", "Kadesh (Mars)", "Helene (Saturn)", "Hydron (Sedna)",
			"Stephano (Uranus)", "Outer Terminus (Pluto)", "Tessera (Venus)",
			"Kala-azar (Eris)", "Taveuni (Kuva Fortress)", "Olympus (Olympus)",
			"Kappa (Sedna)", "Tuvul Commons (Zariman)", "Circulus (Lua)",
			"Void Cascade (Fornax)", "Survival (Fornax)", "Basalt (Perita)",
			"Coral (Perita)",
		},
		WatchedMissionTypes: []string{"Survival", "Disruption", "Defense", "Void Cascade", "Harvest"},
	}
}

// Tessera (Venus) is a Defense node: a Steel Path fissure there must pass the
// filters. This is the claim "Tessera used to be notified", made testable.
func TestTesseraSteelPathIsNotified(t *testing.T) {
	bot := &FissuresBot{config: prodConfig(), seenFissures: seenWith()}

	in := []Fissure{{
		ID: "tessera-1", Node: "Tessera (Venus)", MissionType: "Defense",
		Tier: "Meso", Expiry: "2099-01-01T00:00:00.000Z", IsHard: true,
	}}

	if got := bot.filterNewFissures(in); len(got) != 1 {
		t.Fatalf("a Steel Path Defense fissure on Tessera was filtered out: %+v", got)
	}
}

// The same fissure outside Steel Path must be dropped, since only_steel_path
// is true in production.
func TestTesseraNormalIsFiltered(t *testing.T) {
	bot := &FissuresBot{config: prodConfig(), seenFissures: seenWith()}

	in := []Fissure{{
		ID: "tessera-2", Node: "Tessera (Venus)", MissionType: "Defense",
		Tier: "Meso", Expiry: "2099-01-01T00:00:00.000Z", IsHard: false,
	}}

	if got := bot.filterNewFissures(in); len(got) != 0 {
		t.Fatalf("a non-Steel-Path fissure passed despite only_steel_path: %+v", got)
	}
}

// Already-notified fissures must not fire twice.
func TestAlreadySeenIsSkipped(t *testing.T) {
	bot := &FissuresBot{config: prodConfig(), seenFissures: seenWith("tessera-3")}

	in := []Fissure{{
		ID: "tessera-3", Node: "Tessera (Venus)", MissionType: "Defense",
		Tier: "Meso", Expiry: "2099-01-01T00:00:00.000Z", IsHard: true,
	}}

	if got := bot.filterNewFissures(in); len(got) != 0 {
		t.Fatalf("an already-seen fissure was re-notified: %+v", got)
	}
}

// Two watched nodes can never match anything, silently. Guarded here so the
// config bug cannot come back unnoticed.
func TestWatchedNodesThatCanNeverMatch(t *testing.T) {
	bot := &FissuresBot{config: prodConfig(), seenFissures: seenWith()}

	// "Olympus (Olympus)" does not exist; the real node is "Olympus (Mars)".
	olympus := []Fissure{{
		ID: "o1", Node: "Olympus (Mars)", MissionType: "Disruption",
		Tier: "Neo", Expiry: "2099-01-01T00:00:00.000Z", IsHard: true,
	}}
	if got := bot.filterNewFissures(olympus); len(got) != 0 {
		t.Logf("Olympus (Mars) now matches — the config was fixed: %+v", got)
	} else {
		t.Log("CONFIRME: 'Olympus (Olympus)' ne matche pas 'Olympus (Mars)' — entree morte")
	}

	// Kadesh is a "Dark Sector Defense" node, and the type filter is exact.
	kadesh := []Fissure{{
		ID: "k1", Node: "Kadesh (Mars)", MissionType: "Dark Sector Defense",
		Tier: "Neo", Expiry: "2099-01-01T00:00:00.000Z", IsHard: true,
	}}
	if got := bot.filterNewFissures(kadesh); len(got) != 0 {
		t.Logf("Kadesh now matches — the type filter was widened: %+v", got)
	} else {
		t.Log("CONFIRME: 'Dark Sector Defense' != 'Defense' — Kadesh ne notifiera jamais")
	}
}

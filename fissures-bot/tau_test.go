package main

import (
	"testing"

	worldstate "warframe-worldstate"
)

// Demande du 2026-12-11 : nouvelles missions a reliques dans le systeme Tau,
// Fornax (Void Cascade, Survival) et Perita (Harvest). Fissures Steel Path
// telles que warframestat les servait ce jour-la : node brut, type brut.
func TestFissuresTauSteelPathAnnoncees(t *testing.T) {
	bot := &FissuresBot{config: prodConfig(), seenFissures: seenWith()}

	raw := []Fissure{
		{ID: "tau-cascade", Node: "TauNode104", MissionType: "Void Cascade", Tier: "Omnia", Expiry: "2099-01-01T00:00:00.000Z", IsHard: true},
		{ID: "tau-survival", Node: "TauNode124", MissionType: "Survival", Tier: "Omnia", Expiry: "2099-01-01T00:00:00.000Z", IsHard: true},
		{ID: "tau-harvest", Node: "TauNode156", MissionType: "Convoy_defense", Tier: "Omnia", Expiry: "2099-01-01T00:00:00.000Z", IsHard: true},
		// Vue le 2026-12-15 : Coral (Perita), en Defense.
		{ID: "tau-defense", Node: "TauNode155", MissionType: "Defense", Tier: "Omnia", Expiry: "2099-01-01T00:00:00.000Z", IsHard: true},
		// Hors Steel Path : ecartee, only_steel_path est vrai en prod.
		{ID: "tau-harvest-normale", Node: "TauNode156", MissionType: "Convoy_defense", Tier: "Omnia", Expiry: "2099-01-01T00:00:00.000Z", IsHard: false},
	}

	// Sans correction, rien ne passe : c'etait le comportement avant le fix.
	if got := bot.filterNewFissures(raw); len(got) != 0 {
		t.Fatalf("les cles brutes ne devraient matcher aucun filtre: %+v", got)
	}

	// Meme traitement que fetchFissures.
	fixed := make([]Fissure, len(raw))
	for i, f := range raw {
		f.Node, f.MissionType = worldstate.CanonicalFissure(f.Node, f.MissionType)
		fixed[i] = f
	}

	got := bot.filterNewFissures(fixed)
	want := map[string]string{
		"tau-cascade":  "Void Cascade (Fornax)",
		"tau-survival": "Survival (Fornax)",
		"tau-harvest":  "Basalt (Perita)",
		"tau-defense":  "Coral (Perita)",
	}
	if len(got) != len(want) {
		t.Fatalf("%d fissures retenues, %d attendues: %+v", len(got), len(want), got)
	}
	for _, f := range got {
		if want[f.ID] != f.Node {
			t.Errorf("%s: node %q, attendu %q", f.ID, f.Node, want[f.ID])
		}
	}
}

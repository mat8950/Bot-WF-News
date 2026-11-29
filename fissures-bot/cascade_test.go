package main

import (
	"strings"
	"testing"
)

// Question posee le 2026-11-29 : les fissures Void Cascade sont-elles bien
// prises en compte ? Fissure reelle du jour (meme identifiant, memes libelles
// que /pc/fissures), passee au filtre et au calcul des mentions avec un role
// configure pour ce type (identifiant fictif : le depot est public).
func TestVoidCascadeSteelPathAnnonceeEtPingee(t *testing.T) {
	const cascadeRole = "100000000000000001"

	cfg := prodConfig()
	cfg.PingRoles = PingRoles{MissionTypes: map[string]string{"Void Cascade": cascadeRole}}
	bot := &FissuresBot{config: cfg, seenFissures: seenWith()}

	in := []Fissure{
		{ID: "6b0c5923af9cb41d55457492", Node: "Tuvul Commons (Zariman)", MissionType: "Void Cascade",
			Tier: "Omnia", Expiry: "2099-01-01T00:00:00.000Z", IsHard: true},
		// La meme hors Steel Path : ecartee, only_steel_path est vrai en prod.
		{ID: "cascade-normale", Node: "Tuvul Commons (Zariman)", MissionType: "Void Cascade",
			Tier: "Omnia", Expiry: "2099-01-01T00:00:00.000Z", IsHard: false},
	}

	got := bot.filterNewFissures(in)
	if len(got) != 1 || got[0].ID != "6b0c5923af9cb41d55457492" {
		t.Fatalf("seule la Void Cascade Steel Path doit passer, obtenu %+v", got)
	}

	pings := bot.collectRolePings(&got[0])
	if len(pings) != 1 || pings[0] != "<@&"+cascadeRole+">" {
		t.Errorf("role Void Cascade non mentionne: %v", pings)
	}

	embed := bot.createFissureEmbed(&got[0])
	if embed.Title != "Tuvul Commons (Zariman)" || !strings.Contains(embed.Description, "**Void Cascade** — Omnia") {
		t.Errorf("embed inattendu: titre %q, description %q", embed.Title, embed.Description)
	}
	if embed.Author == nil || embed.Author.Name != "Fissure Steel Path" {
		t.Errorf("en-tete inattendu: %+v", embed.Author)
	}

	if d := describeFissure(&got[0]); d != "Void Cascade · Tuvul Commons (Zariman) · Omnia SP (6b0c5923af9cb41d55457492)" {
		t.Errorf("ligne de journal inattendue: %q", d)
	}
}

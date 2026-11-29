package worldstate

// Test de bout en bout contre les vraies sources.
//
// Ignore par defaut (`go test -short` ou absence du drapeau) : la suite normale
// ne doit pas dependre du reseau. On l'active a la main pour verifier qu'un
// changement de schema en amont n'a rien casse :
//
//	go test -run TestLive -v ./...
//
// C'est l'outil de diagnostic a rejouer le jour ou un bot se remet a se taire.

import (
	"context"
	"encoding/json"
	"flag"
	"os"
	"testing"
	"time"
)

var live = flag.Bool("live", false, "interroger les vraies sources")

func TestLiveConversionDesSixContenus(t *testing.T) {
	if !*live {
		t.Skip("test reseau: relancer avec -live")
	}

	dir := t.TempDir()
	c := New("Warframe-Worldstate-Test/1.0", 10*time.Minute)
	c.CacheDir = dir
	c.ForceSource = "de" // on veut eprouver le repli, pas la source primaire

	cases := []struct {
		kind    Kind
		primary string
		// champs attendus non vides dans la premiere entree
		check func(t *testing.T, data []byte)
	}{
		{KindFissures, "https://api.warframestat.us/pc/fissures", func(t *testing.T, data []byte) {
			var out []outFissure
			mustDecode(t, data, &out)
			if len(out) == 0 {
				t.Fatal("aucune fissure")
			}
			f := out[0]
			requireAll(t, "fissure", map[string]string{
				"id": f.ID, "node": f.Node, "missionType": f.MissionType,
				"tier": f.Tier, "expiry": f.Expiry,
			})
			t.Logf("%d fissures — ex: %s / %s / %s (SP=%v)", len(out), f.Node, f.MissionType, f.Tier, f.IsHard)
		}},
		{KindInvasions, "https://api.warframestat.us/pc/invasions", func(t *testing.T, data []byte) {
			var out []outInvasion
			mustDecode(t, data, &out)
			if len(out) == 0 {
				t.Skip("aucune invasion en cours")
			}
			i := out[0]
			requireAll(t, "invasion", map[string]string{"id": i.ID, "node": i.Node})
			if len(i.RewardTypes) == 0 {
				t.Error("rewardTypes vide: le filtre du bot ne matcherait jamais")
			}
			if i.Completion < 0 || i.Completion > 100 {
				t.Errorf("completion hors bornes: %v", i.Completion)
			}
			t.Logf("%d invasions — ex: %s, %.1f%%, recompenses %v", len(out), i.Node, i.Completion, i.RewardTypes)
		}},
		{KindArchonHunt, "https://api.warframestat.us/pc/archonHunt", func(t *testing.T, data []byte) {
			var a outArchonHunt
			mustDecode(t, data, &a)
			requireAll(t, "archon", map[string]string{"id": a.ID, "boss": a.Boss, "expiry": a.Expiry})
			if len(a.Missions) != 3 {
				t.Errorf("3 missions attendues, obtenu %d", len(a.Missions))
			}
			for _, m := range a.Missions {
				requireAll(t, "mission archon", map[string]string{"node": m.Node, "type": m.Type})
			}
			t.Logf("%s (%s) — %v", a.Boss, a.Faction, missionSummary(a.Missions))
		}},
		{KindNews, "https://api.warframestat.us/pc/news", func(t *testing.T, data []byte) {
			var out []outNews
			mustDecode(t, data, &out)
			if len(out) == 0 {
				t.Fatal("aucune actualite")
			}
			for _, n := range out {
				if n.Message == "" {
					t.Error("actualite sans message")
				}
			}
			t.Logf("%d actualites — ex: %q -> %s", len(out), truncate(out[0].Message, 50), out[0].Link)
		}},
		{KindSortie, "https://api.warframestat.us/pc/sortie", func(t *testing.T, data []byte) {
			var s outSortie
			mustDecode(t, data, &s)
			requireAll(t, "sortie", map[string]string{"id": s.ID, "boss": s.Boss, "expiry": s.Expiry})
			if len(s.Variants) != 3 {
				t.Errorf("3 variantes attendues, obtenu %d", len(s.Variants))
			}
			for _, v := range s.Variants {
				requireAll(t, "variante", map[string]string{"node": v.Node, "missionType": v.MissionType, "modifier": v.Modifier})
			}
			t.Logf("%s (%s) — %s / %s", s.Boss, s.Faction, s.Variants[0].Node, s.Variants[0].Modifier)
		}},
		{KindVoidTrader, "https://api.warframestat.us/pc/voidTrader", func(t *testing.T, data []byte) {
			var v outVoidTrader
			mustDecode(t, data, &v)
			requireAll(t, "baro", map[string]string{"id": v.ID, "activation": v.Activation, "expiry": v.Expiry})
			t.Logf("%s a %s — actif=%v, %d objets", v.Character, v.Location, v.Active, len(v.Inventory))
		}},
	}

	for _, tc := range cases {
		t.Run(string(tc.kind), func(t *testing.T) {
			res, err := c.Fetch(context.Background(), tc.kind, tc.primary)
			if err != nil {
				t.Fatalf("Fetch: %v", err)
			}
			if res.Source != SourceDE {
				t.Fatalf("source %q, attendu %q", res.Source, SourceDE)
			}
			tc.check(t, res.Data)
		})
	}

	if entries, err := os.ReadDir(dir); err == nil {
		t.Logf("tables mises en cache: %d fichier(s)", len(entries))
	}
}

func mustDecode(t *testing.T, data []byte, v any) {
	t.Helper()
	if err := json.Unmarshal(data, v); err != nil {
		t.Fatalf("le JSON produit n'est pas decodable: %v\n%s", err, truncate(string(data), 300))
	}
}

func requireAll(t *testing.T, what string, fields map[string]string) {
	t.Helper()
	for name, value := range fields {
		if value == "" {
			t.Errorf("%s: champ %q vide", what, name)
		}
	}
}

func missionSummary(missions []outMission) []string {
	var out []string
	for _, m := range missions {
		out = append(out, m.Type+" @ "+m.Node)
	}
	return out
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}

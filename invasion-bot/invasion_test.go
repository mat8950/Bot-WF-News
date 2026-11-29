package main

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	wflog "warframe-log"
)

func testInvasionBot() *InvasionBot {
	return &InvasionBot{
		config: &Config{
			InvasionRoles: map[string]string{
				"fieldron_role":       "111",
				"nav_coordinate_role": "222",
				"sheev_role":          "333",
				"exilus_role":         "444",
				"reactor_role":        "555",
			},
			InvasionWebhooks: map[string]string{},
		},
		seenInvasions: wflog.NewSeen(seenKeep),
	}
}

// Shapes taken from /pc/invasions on 2026-11-29 (same ids as the live data).
func invasionWith(id string, rewardTypes []string, items ...string) Invasion {
	inv := Invasion{ID: id, Node: "Neso (Neptune)", RewardTypes: rewardTypes}
	for _, it := range items {
		inv.Defender.Reward.CountedItems = append(inv.Defender.Reward.CountedItems, Item{Count: 1, Type: it})
	}
	return inv
}

// Nav Coordinate and Sheev invasions must now pass the filter and ping their
// role; before, their roles could never fire on their own.
func TestNavCoordinateAndSheevAreAnnounced(t *testing.T) {
	bot := testInvasionBot()

	cases := []struct {
		inv  Invasion
		role string
	}{
		{invasionWith("6b0b55ea15c3043db297793d", []string{"mutalist"}, "Mutalist Alad V Nav Coordinate"), "222"},
		{invasionWith("sheev", []string{"other"}, "Sheev Hilt"), "333"},
	}

	for _, c := range cases {
		if got := bot.filterNewInvasions([]Invasion{c.inv}); len(got) != 1 {
			t.Errorf("%s: filtered out", c.inv.ID)
			continue
		}
		roles, _ := bot.getInvasionRolesAndWebhooks(&c.inv)
		if len(roles) != 1 || roles[0] != c.role {
			t.Errorf("%s: roles %v, want [%s]", c.inv.ID, roles, c.role)
		}
	}
}

// What was announced before must still be, and what was ignored (credits,
// common resources) must still be ignored.
func TestValuableFilterUnchangedOtherwise(t *testing.T) {
	bot := testInvasionBot()

	kept := []Invasion{
		invasionWith("6b0b70de5653cb192a454020", []string{"fieldron"}, "Fieldron"),
		invasionWith("6b0b54bede7c3dad1783bb87", []string{"exilus", "reactor"}, "Exilus Adapter Blueprint", "Orokin Reactor Blueprint"),
	}
	dropped := []Invasion{
		invasionWith("credits", []string{"credits"}),
		invasionWith("endo", []string{"endo"}, "Endo"),
		// Common resources stay ignored: the new name keywords only target
		// the two rewards that have a role of their own.
		invasionWith("alloy", []string{"alloyPlate"}, "Alloy Plate"),
	}

	if got := bot.filterNewInvasions(kept); len(got) != len(kept) {
		t.Errorf("valuable invasions lost: kept %d of %d", len(got), len(kept))
	}
	if got := bot.filterNewInvasions(dropped); len(got) != 0 {
		t.Errorf("worthless invasions announced: %+v", got)
	}
}

// Completed and already-seen invasions stay silent.
func TestCompletedOrSeenInvasionsStaySilent(t *testing.T) {
	bot := testInvasionBot()
	nav := invasionWith("nav-1", []string{"mutalist"}, "Mutalist Alad V Nav Coordinate")

	done := nav
	done.Completed = true
	if got := bot.filterNewInvasions([]Invasion{done}); len(got) != 0 {
		t.Error("a completed invasion was announced")
	}

	bot.seenInvasions.Add("nav-1", time.Now())
	if got := bot.filterNewInvasions([]Invasion{nav}); len(got) != 0 {
		t.Error("an already-announced invasion was announced again")
	}
}

// inTempDir fait tourner le test dans un dossier vide : le registre est ecrit
// dans le dossier courant et ne doit pas toucher au vrai.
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

// Le registre de prod (format {"id": true}) est relu sans perte puis borne :
// une invasion annoncee il y a plus de 30 jours et absente du flux est oubliee,
// une invasion encore listee ne l'est jamais, quel que soit son age.
func TestRegistreDesInvasionsMigreEtBorne(t *testing.T) {
	inTempDir(t)
	legacy := map[string]bool{"6b0b55ea15c3043db297793d": true, "terminee-depuis-longtemps": true}
	data, _ := json.Marshal(legacy)
	os.WriteFile(seenFile, data, 0o644)

	bot := testInvasionBot()
	bot.loadSeenData()
	if bot.seenInvasions.Len() != 2 {
		t.Fatalf("%d entree(s) relue(s), attendu 2", bot.seenInvasions.Len())
	}
	if written, _ := os.ReadFile(seenFile); strings.Contains(string(written), "true") {
		t.Errorf("le fichier doit etre reecrit au format date des le chargement: %s", written)
	}

	later := time.Now().Add(31 * 24 * time.Hour)
	// Invasion de valeur : sans le registre, le filtre la laisserait passer.
	live := []Invasion{invasionWith("6b0b55ea15c3043db297793d", []string{"mutalist"}, "Mutalist Alad V Nav Coordinate")}
	if n := bot.forgetExpired(live, later); n != 1 {
		t.Fatalf("%d invasion(s) oubliee(s), attendu 1", n)
	}
	if !bot.seenInvasions.Has("6b0b55ea15c3043db297793d") {
		t.Error("une invasion encore en ligne a ete oubliee : elle serait annoncee une seconde fois")
	}
	if got := bot.filterNewInvasions(live); len(got) != 0 {
		t.Errorf("une invasion deja annoncee repasse le filtre: %+v", got)
	}
}

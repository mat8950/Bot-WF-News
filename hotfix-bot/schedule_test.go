package main

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"
)

func at(hhmm string) time.Time {
	t, err := time.Parse(time.RFC3339, "2026-11-29T"+hhmm+":00Z")
	if err != nil {
		panic(err)
	}
	return t
}

// hotfix_interval etait lu puis ignore : le pas de 4 h etait code en dur. La
// prod demande 1 h (orchestrator-config.json) et doit l'obtenir.
func TestHotfixIntervalRespecte(t *testing.T) {
	cases := []struct {
		name  string
		hours int
		now   time.Time
		want  time.Time
	}{
		{"prod, 1 h", 1, at("17:32"), at("18:15")},
		{"1 h, avant le quart", 1, at("17:10"), at("17:15")},
		{"4 h, comme avant", 4, at("17:32"), at("20:15")},
		{"4 h, pile sur un creneau", 4, at("04:15"), at("08:15")},
		{"4 h, passage a minuit", 4, at("23:50"), at("23:50").Add(25 * time.Minute)},
		{"24 h", 24, at("17:32"), at("23:50").Add(25 * time.Minute)},
		{"absent, 4 h par defaut", 0, at("17:32"), at("20:15")},
	}
	for _, c := range cases {
		bot := &HotfixBot{config: &Config{PollInterval: c.hours}}
		if got := bot.getNextScheduledTime(c.now); !got.Equal(c.want) {
			t.Errorf("%s: prochain passage %s, attendu %s", c.name, got.Format(time.RFC3339), c.want.Format(time.RFC3339))
		}
	}
}

// Sans configuration du tout (bot construit a la main), pas de panique.
func TestHotfixSansConfig(t *testing.T) {
	bot := &HotfixBot{}
	if got := bot.getNextScheduledTime(at("17:32")); !got.Equal(at("20:15")) {
		t.Errorf("prochain passage %s, attendu 20:15", got.Format(time.RFC3339))
	}
}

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

// Le flux news garde des articles pendant des mois et le filtre n'a pas de
// limite d'age. Un hotfix encore dans le flux n'est donc jamais oublie, meme
// annonce il y a longtemps : sinon il serait annonce une seconde fois.
func TestRegistreDesHotfixesMigreEtBorne(t *testing.T) {
	inTempDir(t)
	legacy := map[string]bool{"toujours-dans-le-flux": true, "sorti-du-flux": true}
	data, _ := json.Marshal(legacy)
	os.WriteFile(seenFile, data, 0o644)

	bot := &HotfixBot{config: &Config{HotfixRoles: map[string]string{}}}
	bot.loadSeenData()
	if written, _ := os.ReadFile(seenFile); strings.Contains(string(written), "true") {
		t.Errorf("le fichier doit etre reecrit au format date des le chargement: %s", written)
	}

	later := time.Now().Add(91 * 24 * time.Hour)
	news := []NewsItem{{ID: "toujours-dans-le-flux", Message: "Caliban Prime: Hotfix 39.1.3"}}
	if n := bot.forgetExpired(news, later); n != 1 {
		t.Fatalf("%d hotfix(es) oublie(s), attendu 1", n)
	}
	if got := bot.filterNewHotfixes(news); len(got) != 0 {
		t.Errorf("un hotfix deja annonce et toujours dans le flux repasse le filtre: %+v", got)
	}
}

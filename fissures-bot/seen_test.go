package main

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	wflog "warframe-log"
)

// seenWith rend un registre contenant les identifiants donnes, annonces a
// l'instant.
func seenWith(ids ...string) *wflog.Seen {
	s := wflog.NewSeen(seenKeep)
	for _, id := range ids {
		s.Add(id, time.Now())
	}
	return s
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

// Le registre de prod (format {"id": true}, 4 551 entrees le 2026-11-29) est
// relu sans perte, reecrit au format date, puis borne : une semaine plus tard,
// seules les fissures encore en ligne y restent.
func TestRegistreDesFissuresMigreEtBorne(t *testing.T) {
	inTempDir(t)
	legacy := map[string]bool{"6b0c5923af9cb41d55457492": true, "fini-1": true, "fini-2": true}
	data, _ := json.Marshal(legacy)
	os.WriteFile(seenFile, data, 0o644)

	bot := &FissuresBot{config: prodConfig()}
	bot.loadSeenData()

	if bot.seenFissures.Len() != 3 {
		t.Fatalf("%d entree(s) relue(s), attendu 3", bot.seenFissures.Len())
	}
	written, _ := os.ReadFile(seenFile)
	if strings.Contains(string(written), "true") {
		t.Errorf("le fichier doit etre reecrit au format date des le chargement: %s", written)
	}

	// Huit jours plus tard, une seule fissure est encore dans le flux.
	later := time.Now().Add(8 * 24 * time.Hour)
	live := []Fissure{{ID: "6b0c5923af9cb41d55457492"}, {ID: "jamais-annoncee"}}
	if n := bot.forgetExpired(live, later); n != 2 {
		t.Fatalf("%d fissure(s) oubliee(s), attendu 2", n)
	}
	if !bot.seenFissures.Has("6b0c5923af9cb41d55457492") {
		t.Error("une fissure encore en ligne a ete oubliee : elle serait annoncee une seconde fois")
	}
}

// Un test a blanc ne persiste rien, migration comprise.
func TestDryRunNEcritPasLeRegistre(t *testing.T) {
	inTempDir(t)
	os.WriteFile(seenFile, []byte(`{"a":true}`), 0o644)

	bot := &FissuresBot{config: prodConfig(), dryRun: true}
	bot.loadSeenData()

	if data, _ := os.ReadFile(seenFile); string(data) != `{"a":true}` {
		t.Errorf("le registre a ete reecrit en dry-run: %s", data)
	}
}

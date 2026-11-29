package wflog

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

var (
	jour0   = time.Date(2026, 11, 29, 18, 0, 0, 0, time.UTC)
	semaine = 7 * 24 * time.Hour
)

// Le fichier de prod est a l'ancien format {"id": true}. Rien ne doit etre perdu
// a la lecture : chaque identifiant reste connu, avec la date de migration.
func TestAncienFormatRelu(t *testing.T) {
	path := filepath.Join(t.TempDir(), "seen_fissures.json")
	os.WriteFile(path, []byte(`{"6b0c5923af9cb41d55457492":true,"ancienne":true}`+"\n"), 0o644)

	s, migrated, err := LoadSeen(path, semaine, jour0)
	if err != nil {
		t.Fatal(err)
	}
	if migrated != 2 || s.Len() != 2 {
		t.Fatalf("migrated=%d len=%d, attendu 2 et 2", migrated, s.Len())
	}
	if !s.Has("6b0c5923af9cb41d55457492") || !s.Has("ancienne") {
		t.Fatal("un identifiant de l'ancien format a ete perdu : il serait annonce une seconde fois")
	}

	// Migrees le jour 0, ces entrees ne peuvent pas partir avant keep.
	if n := s.Prune(jour0.Add(semaine-time.Minute), nil); n != 0 {
		t.Errorf("%d entree(s) oubliee(s) avant la fin du delai de garde", n)
	}
	if n := s.Prune(jour0.Add(semaine+time.Minute), nil); n != 2 {
		t.Errorf("%d entree(s) oubliee(s) apres le delai, attendu 2", n)
	}
}

// Le cas reel du 2026-11-29 : 4 551 identifiants a l'ancien format, dont
// quelques fissures encore en ligne. Apres le delai, il ne doit rester que
// celles-la.
func TestRegistreDeProdBorneSansOublierCeQuiEstEnLigne(t *testing.T) {
	path := filepath.Join(t.TempDir(), "seen_fissures.json")
	legacy := map[string]bool{}
	for i := 0; i < 4551; i++ {
		legacy[fmt.Sprintf("id-%04d", i)] = true
	}
	data, _ := json.Marshal(legacy)
	os.WriteFile(path, data, 0o644)

	s, _, err := LoadSeen(path, semaine, jour0)
	if err != nil {
		t.Fatal(err)
	}

	live := []string{"id-0007", "id-4550", "pas-encore-annoncee"}
	s.Prune(jour0.Add(8*24*time.Hour), live)

	if s.Len() != 2 || !s.Has("id-0007") || !s.Has("id-4550") {
		t.Fatalf("il devait rester exactement les 2 fissures en ligne, reste %d", s.Len())
	}
	if s.Has("pas-encore-annoncee") {
		t.Error("Prune ne doit jamais ajouter un identifiant")
	}
}

// Un contenu en ligne n'est jamais oublie, meme tres vieux : une invasion peu
// jouee peut durer bien plus longtemps que prevu.
func TestPruneGardeLeRecentEtLEnLigne(t *testing.T) {
	s := NewSeen(semaine)
	s.Add("vieille-en-ligne", jour0.Add(-60*24*time.Hour))
	s.Add("vieille-hors-ligne", jour0.Add(-8*24*time.Hour))
	s.Add("recente-hors-ligne", jour0.Add(-time.Hour))

	if n := s.Prune(jour0, []string{"vieille-en-ligne"}); n != 1 {
		t.Fatalf("%d oubli(s), attendu 1", n)
	}
	if !s.Has("vieille-en-ligne") {
		t.Error("un contenu encore en ligne a ete oublie : il serait annonce une seconde fois")
	}
	if !s.Has("recente-hors-ligne") {
		t.Error("une annonce recente a ete oubliee avant son delai")
	}
	if s.Has("vieille-hors-ligne") {
		t.Error("une annonce ancienne et hors ligne doit etre oubliee")
	}
}

// Ecriture puis relecture : le nouveau format porte des dates, ne se migre plus,
// et l'ecriture ne laisse aucun fichier temporaire.
func TestSauvegardeAtomiqueEtRelecture(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "seen_invasions.json")

	s := NewSeen(30 * 24 * time.Hour)
	s.Add("6b0b55ea15c3043db297793d", jour0)
	if err := s.Save(path); err != nil {
		t.Fatal(err)
	}

	data, _ := os.ReadFile(path)
	if !strings.Contains(string(data), `"6b0b55ea15c3043db297793d":"2026-11-29T18:00:00Z"`) {
		t.Errorf("format inattendu: %s", data)
	}

	back, migrated, err := LoadSeen(path, 30*24*time.Hour, jour0.Add(time.Hour))
	if err != nil || migrated != 0 || !back.Has("6b0b55ea15c3043db297793d") {
		t.Fatalf("relecture: err=%v migrated=%d has=%v", err, migrated, back.Has("6b0b55ea15c3043db297793d"))
	}
	// La date d'origine est conservee, pas remplacee par celle de la relecture.
	if back.Prune(jour0.Add(30*24*time.Hour+time.Minute), nil) != 1 {
		t.Error("la date d'annonce n'a pas survecu a la relecture")
	}

	entries, _ := os.ReadDir(dir)
	if len(entries) != 1 {
		t.Errorf("fichiers restants: %d, attendu 1 (pas de .tmp oublie)", len(entries))
	}
}

func TestFichierAbsentOuIllisible(t *testing.T) {
	dir := t.TempDir()

	s, _, err := LoadSeen(filepath.Join(dir, "absent.json"), semaine, jour0)
	if err != nil || s.Len() != 0 {
		t.Errorf("fichier absent: err=%v len=%d, attendu registre vide sans erreur", err, s.Len())
	}

	tronque := filepath.Join(dir, "tronque.json")
	os.WriteFile(tronque, []byte(`{"a":"2026-11-29T18:00:00Z","b":`), 0o644)
	s, _, err = LoadSeen(tronque, semaine, jour0)
	if err == nil {
		t.Error("un fichier tronque doit etre signale")
	}
	if s == nil || s.Len() != 0 {
		t.Error("un fichier illisible doit donner un registre vide utilisable")
	}
}

// Un registre nil (bot construit sans registre dans un test) ne doit pas
// paniquer en lecture.
func TestRegistreNilEnLecture(t *testing.T) {
	var s *Seen
	if s.Has("x") || s.Len() != 0 || s.Prune(jour0, nil) != 0 {
		t.Error("un registre nil doit se comporter comme un registre vide")
	}
}

package wflog

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func readLines(t *testing.T, dir string) []Entry {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}

	var out []Entry
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".jsonl") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
			if line == "" {
				continue
			}
			var entry Entry
			if err := json.Unmarshal([]byte(line), &entry); err != nil {
				t.Fatalf("ligne non structuree: %q (%v)", line, err)
			}
			out = append(out, entry)
		}
	}
	return out
}

// Chaque erreur doit porter un identifiant, et le meme identifiant doit se
// retrouver dans le fichier. C'est ce lien qui permet de partir d'un message
// Discord et d'arriver au contexte complet.
func TestErreurPorteUnIdentifiantRetrouvableDansLeFichier(t *testing.T) {
	dir := t.TempDir()
	l := Init("test", dir, 60*24*time.Hour)
	defer l.Close()

	id := l.Error("fetch", errors.New("boom"), map[string]any{"source": "de"})

	if !strings.HasPrefix(id, "ERR-") || len(id) != 10 {
		t.Fatalf("identifiant mal forme: %q", id)
	}

	found := false
	for _, e := range readLines(t, dir) {
		if e.LogID == id {
			found = true
			if e.Level != LevelError {
				t.Errorf("niveau %q, attendu error", e.Level)
			}
			if e.Fields["error"] != "boom" {
				t.Errorf("l'erreur d'origine doit etre conservee: %v", e.Fields)
			}
			if e.Fields["source"] != "de" {
				t.Errorf("les champs fournis doivent survivre: %v", e.Fields)
			}
		}
	}
	if !found {
		t.Fatalf("identifiant %s absent du journal — le lien Discord/journal serait rompu", id)
	}
}

func TestIdentifiantsDistincts(t *testing.T) {
	dir := t.TempDir()
	l := Init("test", dir, time.Hour)
	defer l.Close()

	seen := map[string]bool{}
	for i := 0; i < 500; i++ {
		id := l.Error("x", errors.New("y"), nil)
		if seen[id] {
			t.Fatalf("collision d'identifiant apres %d tirages: %s", i, id)
		}
		seen[id] = true
	}
}

// Le log standard des bots n'a pas ete reecrit : il doit etre capture tel quel
// et structure automatiquement.
func TestLogStandardCaptureEtStructure(t *testing.T) {
	dir := t.TempDir()
	l := Init("test", dir, time.Hour)
	defer l.Close()

	l.Write([]byte("❌ Error fetching fissures: timeout\n"))
	l.Write([]byte("⚠️  cache servi\n"))
	l.Write([]byte("📬 Sent 2/2 notifications\n"))

	levels := map[Level]int{}
	for _, e := range readLines(t, dir) {
		levels[e.Level]++
		if e.Bot != "test" {
			t.Errorf("bot %q, attendu test", e.Bot)
		}
		if e.Time == "" {
			t.Error("horodatage manquant")
		}
	}

	// Le niveau est devine depuis le pictogramme deja utilise par les bots,
	// plutot que d'imposer la reecriture de tous les appels existants.
	if levels[LevelError] != 1 || levels[LevelWarn] != 1 || levels[LevelInfo] != 1 {
		t.Errorf("niveaux mal deduits: %v", levels)
	}
}

// Un journal qui remplit le disque finit par tuer le service qu'il devait
// aider a diagnostiquer.
func TestRetentionSupprimeLesJournauxTropAnciens(t *testing.T) {
	dir := t.TempDir()

	vieux := filepath.Join(dir, "test-2020-01-01.jsonl")
	recent := filepath.Join(dir, "test-2999-01-01.jsonl")
	for _, p := range []string{vieux, recent} {
		if err := os.WriteFile(p, []byte("{}\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// La purge compare la date de modification, pas le nom du fichier.
	os.Chtimes(vieux, time.Now().Add(-90*24*time.Hour), time.Now().Add(-90*24*time.Hour))

	l := Init("test", dir, 60*24*time.Hour)
	defer l.Close()
	purgeDir(dir, 60*24*time.Hour, 0, time.Now())

	if _, err := os.Stat(vieux); !os.IsNotExist(err) {
		t.Error("un journal de 90 jours doit etre supprime avec une retention de 60")
	}
	if _, err := os.Stat(recent); err != nil {
		t.Error("un journal recent ne doit pas etre supprime")
	}
}

// Un bot ne doit jamais s'arreter parce qu'il n'a pas pu ecrire un log.
func TestDossierInaccessibleNeCassePasLeBot(t *testing.T) {
	fichier := filepath.Join(t.TempDir(), "pas-un-dossier")
	os.WriteFile(fichier, []byte("x"), 0o644)

	l := Init("test", filepath.Join(fichier, "sous-dossier"), time.Hour)
	defer l.Close()

	// Ne doit ni paniquer ni bloquer.
	if id := l.Error("test", errors.New("boom"), nil); id == "" {
		t.Error("un identifiant doit etre rendu meme sans fichier")
	}
	l.Write([]byte("message\n"))
}

// La sante publiee est ce que le watchdog confronte a ses conclusions.
func TestSantePubliieEtRelue(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("WF_LOG_DIR", dir)
	l := Init("fissures", dir, time.Hour)
	defer l.Close()

	RecordFetch("worldstate-de", true, "worldstate WFCD fige", nil)
	RecordDelivery(2)

	health, err := ReadHealth(dir)
	if err != nil {
		t.Fatal(err)
	}
	h, ok := health["fissures"]
	if !ok {
		t.Fatalf("etat du bot absent: %v", health)
	}
	if !h.Working() {
		t.Error("un fetch reussi doit donner un bot en etat de marche")
	}
	if h.Source != "worldstate-de" || !h.Degraded {
		t.Errorf("source ou degradation mal enregistree: %+v", h)
	}
	if h.Deliveries != 2 {
		t.Errorf("livraisons = %d, attendu 2", h.Deliveries)
	}

	// Un echec doit marquer le bot comme non fonctionnel et porter un
	// identifiant exploitable.
	RecordFetch("aucune", true, "les deux sources muettes", errors.New("502"))
	health, _ = ReadHealth(dir)
	h = health["fissures"]
	if h.Working() {
		t.Error("un fetch en echec ne doit pas passer pour fonctionnel")
	}
	if h.LastErrorID == "" {
		t.Error("l'echec doit porter un identifiant de journal")
	}
}

// Trace doit rester visible dans systemd mais ne jamais atterrir dans le
// fichier. Mesure du 2026-08-21 : les battements de coeur representaient 882
// des 895 entrees du bot fissures, soit 98 % du journal, sans porter la moindre
// information.
func TestTraceNEcritPasDansLeFichier(t *testing.T) {
	dir := t.TempDir()
	l := Init("test", dir, time.Hour)
	defer l.Close()

	var systemd strings.Builder
	l.passthrough = &systemd

	Trace("🔍 Checking fissures...")
	Trace("ℹ️ No new fissures found")
	l.Write([]byte("📬 Sent 2/2 notifications\n"))

	entries := readLines(t, dir)
	if len(entries) != 1 {
		t.Fatalf("%d entree(s) dans le fichier, attendu 1: %+v", len(entries), entries)
	}
	if !strings.Contains(entries[0].Message, "Sent 2/2") {
		t.Errorf("mauvaise entree conservee: %q", entries[0].Message)
	}

	// Mais systemd doit tout voir, pour que `journalctl -f` montre un bot vivant.
	out := systemd.String()
	for _, want := range []string{"Checking fissures", "No new fissures", "Sent 2/2"} {
		if !strings.Contains(out, want) {
			t.Errorf("%q absent du flux systemd", want)
		}
	}
}

// Ecriture concurrente pendant que le journal devient inecrivable.
//
// Ce scenario est le seul qui exerce la course corrigee le 2026-08-22 : rotate()
// n'ecrit l.dir = "" que si l'ouverture du fichier echoue, ce qui n'arrive qu'a
// la bascule de minuit sur un dossier devenu inaccessible. Un test qui se
// contente d'ecrire en parallele ne declenche jamais cette ecriture — donc ne
// detecte rien, meme sous -race. Verifie : la version d'avant correction passait
// un tel test sans broncher.
//
// On force donc la rotation en vieillissant l.day, et on rend le dossier
// inouvrable en le remplacant par un fichier.
//
//	go test -race ./...
func TestEcritureConcurrentePendantUneRotationImpossible(t *testing.T) {
	base := t.TempDir()
	dir := filepath.Join(base, "logs")
	l := Init("test", dir, time.Hour)
	defer l.Close()

	l.Write([]byte("amorce\n")) // ouvre le fichier du jour

	// Le dossier devient inouvrable : la prochaine rotation echouera.
	l.mu.Lock()
	if l.file != nil {
		l.file.Close()
		l.file = nil
	}
	l.day = "1970-01-01" // force rotate() a rouvrir
	l.mu.Unlock()
	os.RemoveAll(dir)
	os.WriteFile(dir, []byte("pas un dossier"), 0o644)

	const goroutines, parLot = 8, 40
	var wg sync.WaitGroup
	wg.Add(goroutines)
	for g := 0; g < goroutines; g++ {
		go func(id int) {
			defer wg.Done()
			for i := 0; i < parLot; i++ {
				switch i % 3 {
				case 0:
					l.Write([]byte(fmt.Sprintf("goroutine %d ligne %d\n", id, i)))
				case 1:
					l.Error("boom", errors.New("erreur concurrente"), map[string]any{"g": id})
				default:
					Event("tick", map[string]any{"g": id})
				}
			}
		}(g)
	}
	wg.Wait()

	// Le bot doit survivre a un journal inecrivable: c'est la garantie qui
	// compte ici, pas le contenu du fichier.
	l.mu.Lock()
	stopped := l.dir == ""
	l.mu.Unlock()
	if !stopped {
		t.Error("apres un echec d ouverture, le journal doit se desactiver au lieu de bruiter a chaque ligne")
	}
}

// Ecriture concurrente en marche normale. Ne detecte pas la course ci-dessus
// (voir son commentaire) mais couvre le chemin nominal: entrelacement des
// ecritures, integrite ligne a ligne, et acces concurrent a l'etat de sante.
func TestEcritureConcurrente(t *testing.T) {
	dir := t.TempDir()
	l := Init("test", dir, time.Hour)
	defer l.Close()

	const goroutines, parLot = 8, 50
	var wg sync.WaitGroup
	wg.Add(goroutines)

	for g := 0; g < goroutines; g++ {
		go func(id int) {
			defer wg.Done()
			for i := 0; i < parLot; i++ {
				switch i % 4 {
				case 0:
					l.Write([]byte(fmt.Sprintf("goroutine %d ligne %d\n", id, i)))
				case 1:
					l.Error("boom", errors.New("erreur concurrente"), map[string]any{"g": id})
				case 2:
					Event("tick", map[string]any{"g": id})
				default:
					RecordFetch("worldstate-de", true, "test", nil)
				}
			}
		}(g)
	}
	wg.Wait()

	entries := readLines(t, dir)
	if len(entries) == 0 {
		t.Fatal("aucune entree ecrite")
	}
	for _, e := range entries {
		if e.Bot != "test" || e.Time == "" {
			t.Fatalf("entree corrompue: %+v", e)
		}
	}
}

// Budget de taille (2026-11-29) : au-dela du plafond, les journaux les plus
// anciens partent en premier, tous bots confondus, mais jamais ceux du jour,
// que d'autres bots tiennent ouverts.
func TestBudgetSupprimeLesPlusAnciensSaufCeuxDuJour(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 11, 29, 18, 0, 0, 0, time.UTC)
	const taille = 400 << 10 // 400 Ko par fichier

	fichiers := []struct {
		nom string
		age time.Duration
	}{
		{"fissures-2026-11-01.jsonl", 28 * 24 * time.Hour},
		{"invasion-2026-11-10.jsonl", 19 * 24 * time.Hour},
		{"hotfix-2026-11-20.jsonl", 9 * 24 * time.Hour},
		{"fissures-2026-11-29.jsonl", time.Hour}, // fichier du jour
	}
	for _, f := range fichiers {
		p := filepath.Join(dir, f.nom)
		if err := os.WriteFile(p, make([]byte, taille), 0o644); err != nil {
			t.Fatal(err)
		}
		os.Chtimes(p, now.Add(-f.age), now.Add(-f.age))
	}
	os.WriteFile(filepath.Join(dir, "health-fissures.json"), []byte("{}"), 0o644)

	// 1,6 Mo pour un budget de 1 Mo : les deux plus anciens doivent partir.
	purgeDir(dir, 60*24*time.Hour, 1<<20, now)

	for _, f := range fichiers {
		_, err := os.Stat(filepath.Join(dir, f.nom))
		parti := os.IsNotExist(err)
		doitPartir := f.nom == "fissures-2026-11-01.jsonl" || f.nom == "invasion-2026-11-10.jsonl"
		if parti != doitPartir {
			t.Errorf("%s: supprime=%v, attendu %v", f.nom, parti, doitPartir)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "health-fissures.json")); err != nil {
		t.Error("l'etat de sante n'est pas un journal, il ne doit pas etre purge")
	}

	// Meme seul au-dela du budget, le fichier du jour reste : sa taille est
	// bornee a part, par fichier.
	purgeDir(dir, 60*24*time.Hour, 100<<10, now)
	if _, err := os.Stat(filepath.Join(dir, "fissures-2026-11-29.jsonl")); err != nil {
		t.Error("un fichier du jour a ete supprime pour la taille")
	}
}

// Le fichier du jour est plafonne : passe la limite, une derniere ligne
// l'annonce, puis plus rien jusqu'a minuit. Le flux systemd, lui, garde tout.
func TestFichierDuJourPlafonne(t *testing.T) {
	dir := t.TempDir()
	l := Init("test", dir, time.Hour)
	defer l.Close()

	var systemd strings.Builder
	l.passthrough = &systemd
	l.mu.Lock()
	l.maxFile = 2 << 10
	l.mu.Unlock()

	for i := 0; i < 100; i++ {
		l.Write([]byte(fmt.Sprintf("❌ erreur en boucle numero %03d, rien ne va plus\n", i)))
	}

	entries := readLines(t, dir)
	if len(entries) < 5 || len(entries) > 40 {
		t.Fatalf("%d entrees ecrites pour un plafond de 2 Ko", len(entries))
	}
	last := entries[len(entries)-1]
	if last.Level != LevelWarn || !strings.Contains(last.Message, "journal du jour plein") {
		t.Errorf("la derniere ligne doit expliquer le silence, obtenu %q", last.Message)
	}
	if !strings.Contains(systemd.String(), "numero 099") {
		t.Error("le flux systemd doit continuer a tout recevoir")
	}

	// Un redemarrage en cours de journee rouvre le fichier plein : ni nouvelle
	// ligne, ni second avertissement.
	l.mu.Lock()
	l.file.Close()
	l.file = nil
	l.day = ""
	l.mu.Unlock()
	l.Write([]byte("apres redemarrage\n"))
	if n := len(readLines(t, dir)); n != len(entries) {
		t.Errorf("%d entrees apres reouverture, attendu %d", n, len(entries))
	}
}

func TestBudgetLuDepuisLOrchestrateur(t *testing.T) {
	t.Setenv("WF_LOG_MAX_TOTAL_MB", "12")
	if got := MaxTotal(); got != 12<<20 {
		t.Errorf("MaxTotal = %d, attendu %d", got, 12<<20)
	}
	t.Setenv("WF_LOG_MAX_TOTAL_MB", "n'importe quoi")
	if got := MaxTotal(); got != DefaultMaxTotalMB<<20 {
		t.Errorf("valeur invalide: MaxTotal = %d, attendu le defaut", got)
	}
}

// L'orchestrateur ajuste ses bornes apres avoir lu sa configuration.
func TestSetLimits(t *testing.T) {
	l := Init("orchestrator", t.TempDir(), time.Hour)
	defer l.Close()

	SetLimits(30*24*time.Hour, 20<<20)

	l.mu.Lock()
	defer l.mu.Unlock()
	if l.retention != 30*24*time.Hour || l.maxTotal != 20<<20 || l.maxFile != 2<<20 {
		t.Errorf("bornes non appliquees: retention=%v total=%d fichier=%d", l.retention, l.maxTotal, l.maxFile)
	}
}

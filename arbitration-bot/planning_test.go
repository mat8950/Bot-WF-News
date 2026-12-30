package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

type planningCall struct {
	method, path, wait, body string
}

// planningTestBot tourne sur 60 creneaux, avec Cinxia (S) toutes les 4 h, dans
// un dossier temporaire et contre un faux Discord.
func planningTestBot(t *testing.T, status *int) (*ArbitrationBot, *[]planningCall) {
	t.Helper()
	previous, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(t.TempDir()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chdir(previous) })

	calls := &[]planningCall{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		*calls = append(*calls, planningCall{r.Method, r.URL.Path, r.URL.Query().Get("wait"), string(body)})
		if *status != 0 && r.Method != http.MethodPost {
			w.WriteHeader(*status)
			return
		}
		fmt.Fprintf(w, `{"id":"msg%d"}`, len(*calls))
	}))
	t.Cleanup(server.Close)

	bot := newTestBot(t)
	base := bot.schedule[0].Start
	bot.schedule = nil
	for i := int64(0); i < 60; i++ {
		key := "SolNode5"
		if i%4 == 0 {
			key = "SolNode2"
		}
		bot.schedule = append(bot.schedule, ScheduleEntry{base + i*3600, key})
	}
	bot.dryRun = false
	bot.httpClient = server.Client()
	bot.config.PlanningWebhookURL = server.URL + "/api/webhooks/42/jeton"
	bot.now = func() time.Time { return bot.slotStart(0) }
	return bot, calls
}

func TestPlanningFenetres(t *testing.T) {
	status := 0
	bot, _ := planningTestBot(t, &status)

	text := bot.planningDescription(0)
	near, far, ok := strings.Cut(text, "**12 h suivantes**")
	if !ok {
		t.Fatalf("section 12 h absente:\n%s", text)
	}
	if !strings.Contains(near, "**En cours**") {
		t.Error("mission S en cours absente")
	}
	_, near, _ = strings.Cut(near, "**Prochaines 24 h**")
	// Creneaux 4..24 puis 28..36, sans doublon a la jointure.
	if n := strings.Count(near, "Cinxia"); n != 6 {
		t.Errorf("24 h: %d missions, 6 attendues", n)
	}
	if n := strings.Count(far, "Cinxia"); n != 3 {
		t.Errorf("12 h suivantes: %d missions, 3 attendues", n)
	}
	if strings.Contains(text, "Proteus") {
		t.Error("une mission sans ping est listee")
	}
}

func TestPlanningUnSeulMessageModifie(t *testing.T) {
	status := 0
	bot, calls := planningTestBot(t, &status)

	bot.updatePlanning()
	bot.updatePlanning() // meme creneau : aucun appel
	if len(*calls) != 1 || (*calls)[0].method != http.MethodPost || (*calls)[0].wait != "true" {
		t.Fatalf("une seule publication attendue: %+v", *calls)
	}
	var sent map[string]any
	if err := json.Unmarshal([]byte((*calls)[0].body), &sent); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains((*calls)[0].body, `"allowed_mentions":{"parse":[]}`) || sent["content"] != nil {
		t.Errorf("le planning ne doit mentionner personne: %s", (*calls)[0].body)
	}

	// Redemarrage dans le meme creneau : contenu identique, rien a envoyer.
	bot.planningSlot = 0
	bot.updatePlanning()
	if len(*calls) != 1 {
		t.Fatalf("redemarrage: envoi inutile: %+v", *calls)
	}

	bot.now = func() time.Time { return bot.slotStart(1) }
	bot.updatePlanning()
	if len(*calls) != 2 || (*calls)[1].method != http.MethodPatch || (*calls)[1].path != "/api/webhooks/42/jeton/messages/msg1" {
		t.Fatalf("modification du meme message attendue: %+v", *calls)
	}
}

// midnightSlot renvoie l'index du premier creneau d'un nouveau jour francais.
func midnightSlot(t *testing.T, bot *ArbitrationBot) int {
	t.Helper()
	for i := 1; i < len(bot.schedule); i++ {
		if bot.slotStart(i).In(planningZone).Hour() == 0 {
			return i
		}
	}
	t.Fatal("aucun minuit dans le planning de test")
	return 0
}

func TestPlanningRepublieAMinuit(t *testing.T) {
	status := 0
	bot, calls := planningTestBot(t, &status)
	m := midnightSlot(t, bot)

	bot.now = func() time.Time { return bot.slotStart(m - 1) }
	bot.updatePlanning()
	bot.now = func() time.Time { return bot.slotStart(m) }
	bot.updatePlanning()
	bot.now = func() time.Time { return bot.slotStart(m + 1) }
	bot.updatePlanning()

	var got []string
	for _, c := range *calls {
		got = append(got, c.method+" "+c.path)
	}
	base := "/api/webhooks/42/jeton"
	want := []string{
		"POST " + base,
		"POST " + base, // le nouveau d'abord
		"DELETE " + base + "/messages/msg1",
		"PATCH " + base + "/messages/msg2",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("appels:\n%s\nattendus:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if state := loadState(planningStateFile); state.MessageID != "msg2" || state.Stale != "" {
		t.Errorf("etat inattendu: %+v", state)
	}
}

func TestPlanningSuppressionRetentee(t *testing.T) {
	status := 0
	bot, calls := planningTestBot(t, &status)
	m := midnightSlot(t, bot)
	bot.now = func() time.Time { return bot.slotStart(m - 1) }
	bot.updatePlanning()

	status = http.StatusInternalServerError // touche PATCH et DELETE, pas POST
	bot.now = func() time.Time { return bot.slotStart(m) }
	bot.updatePlanning()
	if state := loadState(planningStateFile); state.MessageID != "msg2" || state.Stale != "msg1" {
		t.Fatalf("l'ancien message doit rester a supprimer: %+v", state)
	}

	status = 0
	bot.now = func() time.Time { return bot.slotStart(m + 1) }
	bot.updatePlanning()
	last := (*calls)[len(*calls)-1]
	if last.method != http.MethodDelete || !strings.HasSuffix(last.path, "/msg1") {
		t.Errorf("suppression non retentee: %+v", last)
	}
	if state := loadState(planningStateFile); state.Stale != "" || state.MessageID != "msg2" {
		t.Errorf("etat inattendu: %+v", state)
	}
}

func TestPlanningAncienEtatSansJour(t *testing.T) {
	status := 0
	bot, calls := planningTestBot(t, &status)
	if err := saveState(planningStateFile, planningState{WebhookID: "42", MessageID: "ancien", Hash: "x"}); err != nil {
		t.Fatal(err)
	}
	bot.updatePlanning()
	if len(*calls) != 1 || (*calls)[0].method != http.MethodPatch {
		t.Fatalf("le message existant doit etre garde: %+v", *calls)
	}
	if state := loadState(planningStateFile); state.Day == "" {
		t.Error("jour non memorise")
	}
}

func TestPlanningMessageSupprimeEtPanne(t *testing.T) {
	status := 0
	bot, calls := planningTestBot(t, &status)
	bot.updatePlanning()

	// Panne : retente au passage suivant, sans creer de second message.
	status = http.StatusInternalServerError
	bot.now = func() time.Time { return bot.slotStart(1) }
	bot.updatePlanning()
	bot.updatePlanning()
	if len(*calls) != 3 || (*calls)[2].method != http.MethodPatch {
		t.Fatalf("deux PATCH attendus pendant la panne: %+v", *calls)
	}

	// Message supprime a la main : republie.
	status = http.StatusNotFound
	bot.updatePlanning()
	if len(*calls) != 5 || (*calls)[4].method != http.MethodPost {
		t.Fatalf("republication attendue apres 404: %+v", *calls)
	}
	if state := loadState(planningStateFile); state.MessageID != "msg5" || state.WebhookID != "42" {
		t.Errorf("etat inattendu: %+v", state)
	}
}

func TestPlanningJetonJamaisEcrit(t *testing.T) {
	status := 0
	bot, _ := planningTestBot(t, &status)
	bot.updatePlanning()
	if raw, _ := os.ReadFile(planningStateFile); strings.Contains(string(raw), "jeton") {
		t.Errorf("jeton dans l'etat: %s", raw)
	}

	var logs bytes.Buffer
	log.SetOutput(&logs)
	defer log.SetOutput(os.Stderr)
	bot.config.PlanningWebhookURL = "http://127.0.0.1:1/api/webhooks/43/jeton"
	bot.planningSlot = 0
	bot.updatePlanning()
	if !strings.Contains(logs.String(), "sera retente") || strings.Contains(logs.String(), "jeton") {
		t.Errorf("journal inattendu: %s", logs.String())
	}
}

func TestPlanningDesactiveSansWebhook(t *testing.T) {
	status := 0
	bot, calls := planningTestBot(t, &status)
	bot.config.PlanningWebhookURL = ""
	bot.updatePlanning()
	if len(*calls) != 0 {
		t.Errorf("aucun appel attendu: %+v", *calls)
	}
}

func TestTruncateLines(t *testing.T) {
	text := strings.Repeat("é23456789\n", 20)
	got := truncateLines(text, 55)
	if n := len([]rune(got)); n > 55 || !strings.HasSuffix(got, "9\n…") {
		t.Errorf("coupe incorrecte (%d): %q", n, got)
	}
	if truncateLines("court", 55) != "court" {
		t.Error("un texte court ne doit pas changer")
	}
}

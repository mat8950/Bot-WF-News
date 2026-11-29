package worldstate

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

// Une fois la source primaire reconnue figee, on ne doit plus l'interroger a
// chaque cycle.
//
// Mesure du 2026-08-21 : warframestat n'a ete exploitable que 18 minutes sur
// 14 heures. Le bot fissures lui demandait quand meme /pc/timestamp toutes les
// 60 s pour obtenir 1 440 fois par jour une reponse connue d'avance.
func TestPrimaireFigeeNEstPlusInterrogeeAChaqueCycle(t *testing.T) {
	var timestampHits int64

	tsSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt64(&timestampHits, 1)
		published := time.Now().Add(-2 * time.Hour).UTC().Format("2006-01-02T15:04:05.000Z")
		fmt.Fprintf(w, "%q", published)
	}))
	defer tsSrv.Close()

	deSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, sample)
	}))
	defer deSrv.Close()

	oldTS, oldDE := TimestampURL, DEWorldStateURL
	TimestampURL, DEWorldStateURL = tsSrv.URL, deSrv.URL
	defer func() { TimestampURL, DEWorldStateURL = oldTS, oldDE }()

	c := New("test", 10*time.Minute)
	c.CacheDir = t.TempDir()
	c.PrimaryRecheckInterval = 200 * time.Millisecond
	c.tables = testTables()

	for i := 0; i < 5; i++ {
		res, err := c.Fetch(context.Background(), KindFissures, "http://invalide.test")
		if err != nil {
			t.Fatalf("cycle %d: %v", i, err)
		}
		if res.Source != SourceDE {
			t.Fatalf("cycle %d: source %q, attendu le repli", i, res.Source)
		}
	}

	if n := atomic.LoadInt64(&timestampHits); n != 1 {
		t.Errorf("%d interrogations de la primaire sur 5 cycles, attendu 1", n)
	}

	// L'echeance passee, on doit reverifier : une temporisation qui ne se
	// reveille jamais empecherait de revenir sur la primaire retablie.
	time.Sleep(250 * time.Millisecond)
	if _, err := c.Fetch(context.Background(), KindFissures, "http://invalide.test"); err != nil {
		t.Fatal(err)
	}
	if n := atomic.LoadInt64(&timestampHits); n != 2 {
		t.Errorf("apres l'echeance: %d interrogations, attendu 2", n)
	}
}

// Des que la primaire repart, on doit y revenir immediatement, sans attendre
// l'echeance de reverification.
func TestRetourImmediatDesQueLaPrimaireRepart(t *testing.T) {
	var stale atomic.Bool
	stale.Store(true)

	tsSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		age := time.Minute
		if stale.Load() {
			age = 2 * time.Hour
		}
		fmt.Fprintf(w, "%q", time.Now().Add(-age).UTC().Format("2006-01-02T15:04:05.000Z"))
	}))
	defer tsSrv.Close()

	primarySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `[{"id":"p1","node":"Hydron (Sedna)","missionType":"Defense","tier":"Axi","expiry":"2099-01-01T00:00:00.000Z"}]`)
	}))
	defer primarySrv.Close()

	deSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, sample)
	}))
	defer deSrv.Close()

	oldTS, oldDE := TimestampURL, DEWorldStateURL
	TimestampURL, DEWorldStateURL = tsSrv.URL, deSrv.URL
	defer func() { TimestampURL, DEWorldStateURL = oldTS, oldDE }()

	c := New("test", 10*time.Minute)
	c.CacheDir = t.TempDir()
	c.PrimaryRecheckInterval = 50 * time.Millisecond
	c.tables = testTables()

	res, _ := c.Fetch(context.Background(), KindFissures, primarySrv.URL)
	if res.Source != SourceDE {
		t.Fatalf("source %q, attendu le repli", res.Source)
	}

	stale.Store(false)
	time.Sleep(60 * time.Millisecond)

	res, err := c.Fetch(context.Background(), KindFissures, primarySrv.URL)
	if err != nil {
		t.Fatal(err)
	}
	if res.Source != SourceWarframestat {
		t.Errorf("source %q, attendu un retour sur la primaire", res.Source)
	}
	if res.Degraded {
		t.Error("un retour sur la primaire saine n'est pas un mode degrade")
	}

	// Et la temporisation doit avoir ete effacee.
	if skip, _ := c.primaryKnownStale(); skip {
		t.Error("la temporisation doit disparaitre des que la primaire repart")
	}
}

package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	wflog "warframe-log"
)

func healthAt(bot string, age time.Duration, failures int) wflog.Health {
	h := wflog.Health{
		Bot:                 bot,
		Updated:             time.Now().Add(-age).UTC().Format(time.RFC3339),
		ConsecutiveFailures: failures,
	}
	if failures == 0 {
		h.LastSuccess = h.Updated
	}
	return h
}

// Le defaut exact du 2026-08-21 : warframestat fige, alerte rouge annoncant
// « les bots ne voient plus les nouveaux contenus » — alors que six
// notifications sont parties via le repli pendant les 5 h 18 declarees.
func TestPanneEntierementCouverteNAlertePas(t *testing.T) {
	results := []checkResult{
		{ID: "worldstate-freshness", Status: statusDown,
			Detail: "fige depuis 5 h 18", Impact: "les bots ne voient plus les nouveaux contenus"},
		{ID: "de-worldstate", Status: statusOK},
	}
	health := map[string]wflog.Health{
		"fissures": healthAt("fissures", time.Minute, 0),
		"invasion": healthAt("invasion", 2*time.Minute, 0),
	}

	got := reconcileWithReality(results, health)

	// Statut OK = aucune alerte. warframestat dans son regime du 2026-08-21
	// (fige des heures, frais 10 minutes, en boucle) produisait sinon une
	// alerte et un retablissement toutes les six heures pour un non-evenement.
	if got[0].Status != statusOK {
		t.Errorf("statut %v: un service pleinement rendu ne doit declencher aucune alerte", got[0].Status)
	}
	if strings.Contains(got[0].Impact, "ne voient plus") {
		t.Errorf("la consequence contredit les faits mesures: %q", got[0].Impact)
	}
	if !strings.Contains(got[0].Detail, "repli actif") {
		t.Errorf("le detail doit rester consultable dans le journal: %q", got[0].Detail)
	}
}

// Sans repli fonctionnel, le verdict d'origine est le bon et ne doit pas etre
// adouci : la panne est reelle.
func TestPanneNonCouverteResteUnePanne(t *testing.T) {
	results := []checkResult{
		{ID: "worldstate-freshness", Status: statusDown, Detail: "fige", Impact: "les bots ne voient plus rien"},
		{ID: "de-worldstate", Status: statusDown},
	}
	got := reconcileWithReality(results, map[string]wflog.Health{
		"fissures": healthAt("fissures", time.Minute, 3),
	})

	if got[0].Status != statusDown {
		t.Errorf("statut %v, attendu panne franche", got[0].Status)
	}
	if !strings.Contains(got[0].Impact, "ne voient plus") {
		t.Errorf("la consequence d'origine doit tenir: %q", got[0].Impact)
	}
}

// Le repli repond mais un bot ne recoit rien : la panne est ailleurs, on
// n'annonce pas un service pleinement maintenu.
func TestRepliDeboutMaisBotEnEchecResteSignale(t *testing.T) {
	results := []checkResult{
		{ID: "worldstate-freshness", Status: statusDown, Detail: "fige", Impact: "origine"},
		{ID: "de-worldstate", Status: statusOK},
	}
	got := reconcileWithReality(results, map[string]wflog.Health{
		"fissures": healthAt("fissures", time.Minute, 0),
		"invasion": healthAt("invasion", time.Minute, 4),
	})

	if got[0].Status != statusWarn {
		t.Errorf("statut %v, attendu degrade", got[0].Status)
	}
	if strings.Contains(got[0].Impact, "continuent de notifier") {
		t.Errorf("ne pas affirmer que tout va bien quand un bot echoue: %q", got[0].Impact)
	}
}

// Un etat de sante trop ancien ne prouve rien. Le confondre avec « tout va
// bien » recreerait exactement le defaut que cette sonde corrige.
func TestEtatAncienNeVautPasPreuveDeBonneSante(t *testing.T) {
	results := []checkResult{
		{ID: "worldstate-freshness", Status: statusDown, Detail: "fige", Impact: "origine"},
		{ID: "de-worldstate", Status: statusOK},
	}
	got := reconcileWithReality(results, map[string]wflog.Health{
		"fissures": healthAt("fissures", 3*time.Hour, 0),
	})

	if strings.Contains(got[0].Impact, "continuent de notifier") {
		t.Errorf("un etat vieux de 3 h ne prouve pas que le service tourne: %q", got[0].Impact)
	}
}

// Sans aucun etat publie, la sonde doit dire « je ne sais pas », pas « tout va
// bien ».
func TestAbsenceDEtatEstUneIncertitudePasUnSucces(t *testing.T) {
	bot := &WatchdogBot{config: &Config{}}
	t.Setenv("WF_LOG_DIR", t.TempDir())

	r, health := bot.probeBotDelivery()
	if r.Status != statusWarn {
		t.Errorf("statut %v, attendu un avertissement d'incertitude", r.Status)
	}
	if !strings.Contains(r.Detail, "impossible") {
		t.Errorf("le detail doit dire que la verification n'a pas pu avoir lieu: %q", r.Detail)
	}
	if health != nil {
		t.Error("aucun etat ne doit etre rendu")
	}
}

// La sonde « contenu warframestat » mesure elle aussi la seule source primaire.
// Elle produisait le meme bruit que la fraicheur — visible dans les captures de
// l'utilisateur, ou « Contenu warframestat » apparaissait dans un retablissement
// sans qu'il ait jamais subi la moindre coupure.
func TestContenuPrimaireEgalementNeutraliseParLeRepli(t *testing.T) {
	results := []checkResult{
		{ID: "warframestat-content", Status: statusDown, Detail: "aucune fissure retournee", Impact: "source primaire inutilisable"},
		{ID: "de-worldstate", Status: statusOK},
	}
	got := reconcileWithReality(results, map[string]wflog.Health{
		"fissures": healthAt("fissures", time.Minute, 0),
	})

	if got[0].Status != statusOK {
		t.Errorf("statut %v: le repli couvre, aucune alerte ne se justifie", got[0].Status)
	}
}

// Une sonde qui ne concerne pas la source primaire ne doit pas etre adoucie :
// un webhook revoque reste une panne, repli ou pas.
func TestSondesNonPrimairesNeSontPasAdoucies(t *testing.T) {
	results := []checkResult{
		{ID: "webhook-fissures", Status: statusDown, Detail: "revoque", Impact: "ce salon ne recoit plus rien"},
		{ID: "de-worldstate", Status: statusOK},
	}
	got := reconcileWithReality(results, map[string]wflog.Health{
		"fissures": healthAt("fissures", time.Minute, 0),
	})

	if got[0].Status != statusDown {
		t.Errorf("statut %v: un webhook revoque reste une panne", got[0].Status)
	}
	if got[0].Impact != "ce salon ne recoit plus rien" {
		t.Errorf("la consequence ne doit pas etre reecrite: %q", got[0].Impact)
	}
}

// Le cas exact qui a produit 7 fausses alertes le 2026-08-21, une par heure a
// :03. Le bot arbitrage a sa propre source (browse.wf), n'appelle donc jamais
// RecordFetch, mais publie un etat via RecordDelivery a chaque notification.
// Sans LastSuccess, il etait declare « sans donnees » — livrer le faisait
// passer pour mort.
func TestBotSansRecuperationMaisQuiLivreNEstPasUnePanne(t *testing.T) {
	arbitration := wflog.Health{
		Bot:        "arbitration",
		Updated:    time.Now().UTC().Format(time.RFC3339),
		Deliveries: 7,
		// ni LastSuccess ni ConsecutiveFailures : source independante
	}

	if arbitration.Assess() == wflog.VerdictFailing {
		t.Fatal("un bot qui a livre 7 notifications n'est pas en panne")
	}

	bot := &WatchdogBot{config: &Config{}}
	dir := t.TempDir()
	t.Setenv("WF_LOG_DIR", dir)
	writeHealth(t, dir, arbitration)
	writeHealth(t, dir, healthAt("fissures", time.Minute, 0))

	r, _ := bot.probeBotDelivery()
	if r.Status != statusOK {
		t.Errorf("statut %v (%s): aucune panne a signaler", r.Status, r.Detail)
	}
}

// Un bot sans aucune preuve ne doit ni valider ni invalider la reconciliation :
// il ne doit pas empecher la requalification des sondes de source primaire.
func TestBotSansPreuveNeBloquePasLaReconciliation(t *testing.T) {
	results := []checkResult{
		{ID: "worldstate-freshness", Status: statusDown, Detail: "fige", Impact: "origine"},
		{ID: "de-worldstate", Status: statusOK},
	}
	got := reconcileWithReality(results, map[string]wflog.Health{
		"fissures":    healthAt("fissures", time.Minute, 0),
		"arbitration": {Bot: "arbitration", Updated: time.Now().UTC().Format(time.RFC3339), Deliveries: 3},
	})

	if got[0].Status != statusOK {
		t.Errorf("statut %v: un bot a source independante ne doit pas bloquer la requalification", got[0].Status)
	}
}

func writeHealth(t *testing.T, dir string, h wflog.Health) {
	t.Helper()
	data, err := json.Marshal(h)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "health-"+h.Bot+".json"), data, 0o644); err != nil {
		t.Fatal(err)
	}
}

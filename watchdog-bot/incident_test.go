package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// captureBot collecte ce qui serait diffuse au lieu de l'envoyer, pour pouvoir
// affirmer combien de messages partent et ce qu'ils contiennent.
type captureBot struct {
	*WatchdogBot
	sent   []DiscordEmbed
	simple []DiscordEmbed
}

func newCaptureBot(failures, successes int) *captureBot {
	return &captureBot{
		WatchdogBot: &WatchdogBot{
			config: &Config{
				FailuresBeforeAlert:     failures,
				SuccessesBeforeRecovery: successes,
			},
			dryRun: true, // n'ecrit pas watchdog_state.json
			state:  map[string]*checkState{},
		},
	}
}

// feed joue un cycle et retourne les embeds qui seraient partis.
func (c *captureBot) feed(results ...checkResult) []DiscordEmbed {
	before := len(c.sent)
	c.reconcileWith(results, func(detailed, simple DiscordEmbed, _ bool) {
		c.sent = append(c.sent, detailed)
		c.simple = append(c.simple, simple)
	})
	return c.sent[before:]
}

func down(id, detail string) checkResult {
	return checkResult{ID: id, Label: id, Status: statusDown, Detail: detail, Impact: "impact " + id}
}

func warn(id, detail string) checkResult {
	return checkResult{ID: id, Label: id, Status: statusWarn, Detail: detail, Impact: "impact " + id}
}

func ok(id string) checkResult {
	return checkResult{ID: id, Label: id, Status: statusOK, Detail: "ras"}
}

// Le coeur du systeme: une anomelie isolee ne doit reveiller personne, et une
// panne installee ne doit produire qu'un seul message. La panne du 2026-08-20 a
// dure 1 h 57; a 120 s de periode elle aurait produit 58 messages identiques.
func TestUneSeuleAlerteParIncident(t *testing.T) {
	bot := newCaptureBot(2, 2)

	if got := bot.feed(down("worldstate", "fige")); len(got) != 0 {
		t.Fatalf("premier echec: aucune alerte attendue, obtenu %d", len(got))
	}

	if got := bot.feed(down("worldstate", "fige")); len(got) != 1 {
		t.Fatalf("deuxieme echec: 1 alerte attendue, obtenu %d", len(got))
	}

	// La panne continue pendant une heure. Silence total.
	for i := 0; i < 30; i++ {
		if got := bot.feed(down("worldstate", "fige")); len(got) != 0 {
			t.Fatalf("cycle %d: la panne installee ne doit plus rien emettre, obtenu %d", i, len(got))
		}
	}
}

// Le retablissement demande la meme confirmation que la panne, sinon un seul
// cycle chanceux annonce un retour a la normale qui n'a pas eu lieu.
func TestRetablissementConfirmeAvantAnnonce(t *testing.T) {
	bot := newCaptureBot(2, 2)
	bot.feed(down("worldstate", "fige"))
	bot.feed(down("worldstate", "fige")) // incident ouvert

	if got := bot.feed(ok("worldstate")); len(got) != 0 {
		t.Fatalf("un seul cycle sain ne suffit pas a annoncer le retablissement")
	}

	got := bot.feed(ok("worldstate"))
	if len(got) != 1 {
		t.Fatalf("retablissement attendu au deuxieme cycle sain, obtenu %d", len(got))
	}
	// On verifie le titre et l'icone, pas l'en-tete de section : celle-ci
	// disparait quand il n'y a qu'un seul groupe, et c'est voulu.
	if got[0].Title != "Retour a la normale" {
		t.Errorf("titre %q, attendu un retablissement", got[0].Title)
	}
	if !strings.Contains(got[0].Description, "✅") {
		t.Error("le message doit porter l'icone de retablissement")
	}
	if got[0].Color != 0x2ECC71 {
		t.Errorf("un retablissement doit etre vert, obtenu %#x", got[0].Color)
	}
}

// Un hoquet reseau isole entre deux cycles sains ne doit rien declencher.
func TestHoquetIsoleNeDeclencheRien(t *testing.T) {
	bot := newCaptureBot(2, 2)

	bot.feed(ok("worldstate"))
	bot.feed(down("worldstate", "timeout"))
	got := bot.feed(ok("worldstate"))

	if len(bot.sent) != 0 {
		t.Fatalf("un echec isole ne doit produire aucun message, obtenu %d: %+v", len(bot.sent), got)
	}
}

// Toutes les transitions d'un cycle tiennent dans un message. Quand tout tombe
// ensemble — le cas typique — on veut un rapport, pas six notifications.
func TestTransitionsGroupeesDansUnSeulMessage(t *testing.T) {
	bot := newCaptureBot(1, 1)

	got := bot.feed(
		down("worldstate", "fige"),
		down("de-worldstate", "502"),
		warn("clock-drift", "derive"),
	)

	if len(got) != 1 {
		t.Fatalf("3 anomalies simultanees doivent tenir en 1 message, obtenu %d", len(got))
	}
	for _, id := range []string{"worldstate", "de-worldstate", "clock-drift"} {
		if !strings.Contains(got[0].Description, id) {
			t.Errorf("%q absent du rapport:\n%s", id, got[0].Description)
		}
	}
	if got[0].Color != 0xC0392B {
		t.Errorf("une panne franche doit etre rouge, obtenu %#x", got[0].Color)
	}
}

// Un degrade qui devient une panne franche merite d'etre redit. L'inverse non:
// on attend le retablissement complet plutot que d'annoncer une amelioration
// partielle.
func TestAggravationAnnonceeMaisPasLAmelioration(t *testing.T) {
	bot := newCaptureBot(1, 1)

	bot.feed(warn("source", "lent"))        // incident degrade
	got := bot.feed(down("source", "mort")) // aggravation
	if len(got) != 1 {
		t.Fatalf("l'aggravation doit etre annoncee, obtenu %d message(s)", len(got))
	}
	if got[0].Color != 0xC0392B {
		t.Errorf("une aggravation vers la panne franche doit passer au rouge, obtenu %#x", got[0].Color)
	}

	if got := bot.feed(warn("source", "lent")); len(got) != 0 {
		t.Errorf("une amelioration partielle ne doit rien emettre, obtenu %d", len(got))
	}
}

// Un incident doit dire ce qu'il coute, pas seulement qu'il existe.
func TestLeRapportPorteLaConsequence(t *testing.T) {
	bot := newCaptureBot(1, 1)
	got := bot.feed(down("worldstate", "fige depuis 2 h 00"))

	if len(got) != 1 {
		t.Fatal("alerte attendue")
	}
	if !strings.Contains(got[0].Description, "Consequence") {
		t.Errorf("le rapport doit expliciter la consequence:\n%s", got[0].Description)
	}
	if !strings.Contains(got[0].Description, "fige depuis 2 h 00") {
		t.Errorf("le detail de la sonde doit apparaitre:\n%s", got[0].Description)
	}
}

// Discord refuse une description au-dela de 4096 caracteres: le message entier
// serait rejete. On tronque plutot que de tout perdre.
func TestRapportTronqueSousLaLimiteDiscord(t *testing.T) {
	var many []transition
	for i := 0; i < 200; i++ {
		many = append(many, transition{Result: checkResult{
			Label:  fmt.Sprintf("sonde numero %d avec un libelle deliberement long", i),
			Detail: strings.Repeat("detail verbeux ", 10),
			Impact: strings.Repeat("consequence detaillee ", 5),
			Status: statusDown,
		}})
	}

	embed := buildIncidentEmbed(many, nil, nil, time.Now())
	if len(embed.Description) > 4096 {
		t.Fatalf("description de %d caracteres, Discord rejetterait le message", len(embed.Description))
	}
	if !strings.Contains(embed.Description, "tronque") {
		t.Error("une troncature doit etre signalee, sinon le rapport semble complet")
	}
}

// --- Etat persiste ----------------------------------------------------------

// Un redemarrage du watchdog pendant une panne ne doit ni reannoncer
// l'incident, ni oublier d'annoncer son retablissement.
func TestEtatSurvitAuRedemarrage(t *testing.T) {
	dir := t.TempDir()
	old, _ := os.Getwd()
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	defer os.Chdir(old)

	first := &WatchdogBot{
		config: &Config{FailuresBeforeAlert: 1, SuccessesBeforeRecovery: 1},
		state:  map[string]*checkState{},
	}
	var sent int
	first.reconcileWith([]checkResult{down("worldstate", "fige")}, func(DiscordEmbed, DiscordEmbed, bool) { sent++ })
	if sent != 1 {
		t.Fatalf("incident attendu, obtenu %d", sent)
	}

	if _, err := os.Stat(filepath.Join(dir, statePath)); err != nil {
		t.Fatalf("etat non persiste: %v", err)
	}

	// Redemarrage: nouveau bot, meme dossier.
	second := &WatchdogBot{
		config: &Config{FailuresBeforeAlert: 1, SuccessesBeforeRecovery: 1},
		state:  map[string]*checkState{},
	}
	second.loadState()

	sent = 0
	second.reconcileWith([]checkResult{down("worldstate", "fige")}, func(DiscordEmbed, DiscordEmbed, bool) { sent++ })
	if sent != 0 {
		t.Errorf("un redemarrage ne doit pas reannoncer un incident deja connu, obtenu %d", sent)
	}

	second.reconcileWith([]checkResult{ok("worldstate")}, func(DiscordEmbed, DiscordEmbed, bool) { sent++ })
	if sent != 1 {
		t.Errorf("le retablissement doit etre annonce apres redemarrage, obtenu %d", sent)
	}
}

// Deux publics, deux niveaux de detail. Le salon de surveillance recoit le
// diagnostic complet; les salons de contenu de jeu recoivent une ligne par
// incident, sans jargon technique — ils ne doivent pas devenir une console
// d'exploitation.
func TestRapportDetailleEtResumeDivergent(t *testing.T) {
	bot := newCaptureBot(1, 1)
	bot.feed(down("worldstate-freshness", "fige depuis 2 h 19"))

	if len(bot.sent) != 1 || len(bot.simple) != 1 {
		t.Fatalf("un rapport de chaque attendu, obtenu %d/%d", len(bot.sent), len(bot.simple))
	}
	detaille, resume := bot.sent[0].Description, bot.simple[0].Description

	if !strings.Contains(detaille, "fige depuis 2 h 19") {
		t.Errorf("le rapport detaille doit porter le detail de la sonde:\n%s", detaille)
	}
	if !strings.Contains(detaille, "Consequence") {
		t.Errorf("le rapport detaille doit porter la consequence:\n%s", detaille)
	}

	if strings.Contains(resume, "fige depuis") || strings.Contains(resume, "Consequence") {
		t.Errorf("le resume ne doit porter ni detail technique ni consequence:\n%s", resume)
	}
	if !strings.Contains(resume, "worldstate-freshness") {
		t.Errorf("le resume doit quand meme nommer la sonde:\n%s", resume)
	}
	if len(resume) >= len(detaille) {
		t.Errorf("le resume (%d car.) doit etre plus court que le detail (%d car.)", len(resume), len(detaille))
	}

	// Les deux doivent porter la meme gravite: un salon ne doit pas voir
	// « degrade » quand l'autre voit « panne ».
	if bot.sent[0].Color != bot.simple[0].Color || bot.sent[0].Title != bot.simple[0].Title {
		t.Error("detail et resume doivent annoncer la meme gravite")
	}

	// Le resume renvoie vers l'endroit ou comprendre.
	if !strings.Contains(bot.simple[0].Footer.Text, "surveillance") {
		t.Errorf("le resume doit renvoyer vers le salon de surveillance, footer = %q", bot.simple[0].Footer.Text)
	}
}

// Le titre de l'embed et l'en-tete de section disaient la meme chose quand il
// n'y avait qu'un groupe : « Incident » puis « Incident », ce qui se lit comme
// un bug d'affichage. Constate en prod le 2026-08-20 sur le premier vrai
// message recu.
func TestPasDEnTeteRedondanteAvecUneSeuleSection(t *testing.T) {
	bot := newCaptureBot(1, 1)
	bot.feed(down("worldstate-freshness", "fige depuis 2 h 33"))

	for nom, embed := range map[string]DiscordEmbed{"detaille": bot.sent[0], "resume": bot.simple[0]} {
		if embed.Title != "Incident" {
			t.Fatalf("%s: titre inattendu %q", nom, embed.Title)
		}
		if strings.Contains(embed.Description, "__Incident__") {
			t.Errorf("%s: l'en-tete repete le titre:\n%s", nom, embed.Description)
		}
	}
}

// Des qu'il y a plusieurs groupes, les en-tetes redeviennent necessaires: sans
// elles on ne distinguerait pas ce qui tombe de ce qui repart.
func TestEnTetesConserveesQuandPlusieursSections(t *testing.T) {
	bot := newCaptureBot(1, 1)
	bot.feed(down("source-a", "morte"))                        // incident ouvert
	got := bot.feed(ok("source-a"), down("source-b", "morte")) // un retabli + un nouvel incident

	if len(got) != 1 {
		t.Fatalf("un message attendu, obtenu %d", len(got))
	}
	for _, attendu := range []string{"__Incident__", "__Retabli__"} {
		if !strings.Contains(got[0].Description, attendu) {
			t.Errorf("%s manquant alors qu'il y a deux sections:\n%s", attendu, got[0].Description)
		}
	}
}

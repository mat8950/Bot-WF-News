package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// Le verdict croise est la seule sonde qui ne mesure rien elle-meme. Elle ne
// doit crier que quand les DEUX sources sont perdues: tant que le repli
// fonctionne, l'utilisateur continue d'etre notifie et n'a pas a etre reveille.
func TestCeciteSeulementQuandLesDeuxSourcesTombent(t *testing.T) {
	cases := []struct {
		nom      string
		primaire checkStatus
		repli    checkStatus
		want     checkStatus
	}{
		{"les deux vivantes", statusOK, statusOK, statusOK},
		{"primaire figee, repli vivant", statusDown, statusOK, statusOK},
		{"primaire vivante, repli mort", statusOK, statusDown, statusOK},
		{"les deux mortes", statusDown, statusDown, statusDown},
	}

	for _, tc := range cases {
		t.Run(tc.nom, func(t *testing.T) {
			got := deriveBlindness([]checkResult{
				{ID: "worldstate-freshness", Status: tc.primaire},
				{ID: "de-worldstate", Status: tc.repli},
			})
			if got.Status != tc.want {
				t.Errorf("statut %v, attendu %v (%s)", got.Status, tc.want, got.Detail)
			}
		})
	}
}

// Le planning des arbitrages est precalcule jusqu'en 2029. Le vrai risque n'est
// pas que browse.wf tombe — le cache couvre — mais que le cache finisse par ne
// plus couvrir l'heure courante sans que personne ne le remarque.
func TestCouvertureDuPlanningArbitrage(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()

	futur := filepath.Join(dir, "futur.txt")
	os.WriteFile(futur, []byte("1787000000,SolNode1\n4102444800,SolNode2\n"), 0o644)

	covered, until, err := scheduleCoverage(futur, now)
	if err != nil {
		t.Fatalf("lecture: %v", err)
	}
	if !covered {
		t.Errorf("un planning allant jusqu'en 2100 doit couvrir maintenant (jusqu'a %s)", until)
	}

	perime := filepath.Join(dir, "perime.txt")
	os.WriteFile(perime, []byte("1600000000,SolNode1\n1600003600,SolNode2\n"), 0o644)

	covered, _, err = scheduleCoverage(perime, now)
	if err != nil {
		t.Fatalf("lecture: %v", err)
	}
	if covered {
		t.Error("un planning arrete en 2020 ne doit pas etre annonce comme couvrant")
	}

	// Un fichier illisible doit produire une erreur, pas une couverture nulle
	// silencieuse: les deux se traitent differemment.
	if _, _, err := scheduleCoverage(filepath.Join(dir, "absent.txt"), now); err == nil {
		t.Error("un fichier absent doit produire une erreur")
	}

	vide := filepath.Join(dir, "vide.txt")
	os.WriteFile(vide, []byte("\n\n"), 0o644)
	if _, _, err := scheduleCoverage(vide, now); err == nil {
		t.Error("un fichier sans horodatage doit produire une erreur")
	}
}

// La collecte des webhooks balaie l'environnement plutot qu'une liste codee en
// dur, pour qu'un bot ajoute plus tard soit surveille sans qu'on y pense. Elle
// doit en revanche refuser tout ce qui n'est pas un vrai webhook.
func TestCollecteDesWebhooks(t *testing.T) {
	for _, k := range os.Environ() {
		if len(k) > 12 && k[len(k)-12:] == "_WEBHOOK_URL" {
			t.Skip("environnement deja porteur de webhooks, test non isolable")
		}
	}

	t.Setenv("FISSURES_WEBHOOK_URL", "https://discord.com/api/webhooks/1/aaa")
	t.Setenv("ARCHON_WEBHOOK_URL", "https://discord.com/api/webhooks/2/bbb")
	t.Setenv("PLACEHOLDER_WEBHOOK_URL", "https://discord.com/api/webhooks/YOUR_WEBHOOK")
	t.Setenv("AUTRE_WEBHOOK_URL", "https://exemple.invalide/pas-discord")
	t.Setenv("VIDE_WEBHOOK_URL", "")
	t.Setenv("PAS_UN_WEBHOOK", "https://discord.com/api/webhooks/3/ccc")

	got := collectWebhooks()

	if len(got) != 2 {
		t.Fatalf("2 webhooks valides attendus, obtenu %d: %+v", len(got), got)
	}
	// Tri alphabetique: l'ordre de os.Environ() n'est pas garanti, et une
	// diffusion dans un ordre instable rendrait les logs illisibles.
	if got[0].Name != "archon" || got[1].Name != "fissures" {
		t.Errorf("noms ou ordre inattendus: %+v", got)
	}
}

// Un placeholder laisse dans .env a deja coute des mois de notifications
// perdues sur ce projet. Il ne doit jamais etre pris pour un canal valide.
func TestPlaceholderJamaisPrisPourUnCanal(t *testing.T) {
	t.Setenv("TEST_WEBHOOK_URL", "https://discord.com/api/webhooks/YOUR_WEBHOOK_HERE")

	for _, w := range collectWebhooks() {
		if w.Name == "test" {
			t.Fatal("un webhook contenant YOUR_ ne doit pas etre retenu")
		}
	}
}

// Le format natif de Go ("2h5m0s") est illisible dans une alerte Discord.
func TestDureeLisible(t *testing.T) {
	cases := map[time.Duration]string{
		45 * time.Second:               "45 s",
		23 * time.Minute:               "23 min",
		2*time.Hour + 5*time.Minute:    "2 h 05",
		25*time.Hour + 30*time.Minute:  "25 h 30",
		-(2*time.Hour + 5*time.Minute): "2 h 05",
	}

	for d, want := range cases {
		if got := roundedAge(d); got != want {
			t.Errorf("roundedAge(%v) = %q, attendu %q", d, got, want)
		}
	}
}

// L'orchestrateur peut etre mort sans que personne ne le sache: c'est le seul
// incident qu'il ne peut pas signaler lui-meme. L'age de son fichier d'etat est
// donc le signal, et un fichier trop vieux vaut une panne franche.
func TestOrchestrateurMuetDetecteParLAgeDeSonEtat(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "status.json")

	bot := &WatchdogBot{config: &Config{
		OrchestratorStatusPath:          path,
		OrchestratorStatusMaxAgeSeconds: 300,
	}}

	frais := `{"updated":"` + time.Now().UTC().Format(time.RFC3339) + `","bots":[{"name":"fissures","enabled":true,"running":true}]}`
	os.WriteFile(path, []byte(frais), 0o644)
	if got := bot.probeOrchestrator(); got.Status != statusOK {
		t.Errorf("etat frais et bots vivants: attendu OK, obtenu %v (%s)", got.Status, got.Detail)
	}

	vieux := `{"updated":"` + time.Now().Add(-time.Hour).UTC().Format(time.RFC3339) + `","bots":[{"name":"fissures","enabled":true,"running":true}]}`
	os.WriteFile(path, []byte(vieux), 0o644)
	if got := bot.probeOrchestrator(); got.Status != statusDown {
		t.Errorf("etat vieux d'une heure: attendu panne, obtenu %v (%s)", got.Status, got.Detail)
	}

	arrete := `{"updated":"` + time.Now().UTC().Format(time.RFC3339) + `","bots":[{"name":"fissures","enabled":true,"running":false}]}`
	os.WriteFile(path, []byte(arrete), 0o644)
	got := bot.probeOrchestrator()
	if got.Status != statusDown {
		t.Errorf("bot active mais arrete: attendu panne, obtenu %v", got.Status)
	}

	// Un bot desactive volontairement n'est pas une panne.
	desactive := `{"updated":"` + time.Now().UTC().Format(time.RFC3339) + `","bots":[{"name":"sortie","enabled":false,"running":false}]}`
	os.WriteFile(path, []byte(desactive), 0o644)
	if got := bot.probeOrchestrator(); got.Status != statusOK {
		t.Errorf("bot desactive: attendu OK, obtenu %v (%s)", got.Status, got.Detail)
	}
}

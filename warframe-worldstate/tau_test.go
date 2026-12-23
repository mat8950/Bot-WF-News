package worldstate

import (
	"encoding/json"
	"testing"
)

// Fissures du systeme Tau relevees le 2026-12-11 dans le worldstate DE. Ni
// solNodes.json ni missionTypes.json de WFCD ne connaissaient ces cles.
const sampleTau = `{
  "Time": 1797000000,
  "ActiveMissions": [
    {"_id":{"$oid":"tau-cascade"},"Node":"TauNode104","MissionType":"MT_VOID_CASCADE","Modifier":"VoidT6","Hard":true,
     "Activation":{"$date":{"$numberLong":"1797000000000"}},"Expiry":{"$date":{"$numberLong":"1797003600000"}}},
    {"_id":{"$oid":"tau-survival"},"Node":"TauNode124","MissionType":"MT_SURVIVAL","Modifier":"VoidT6","Hard":true,
     "Activation":{"$date":{"$numberLong":"1797000000000"}},"Expiry":{"$date":{"$numberLong":"1797003600000"}}},
    {"_id":{"$oid":"tau-harvest"},"Node":"TauNode156","MissionType":"MT_CONVOY_DEFENSE","Modifier":"VoidT6","Hard":true,
     "Activation":{"$date":{"$numberLong":"1797000000000"}},"Expiry":{"$date":{"$numberLong":"1797003600000"}}}
  ]
}`

// Le repli DE doit nommer les nodes Tau et le type Harvest au lieu de rendre
// la cle brute — ou, pour MT_CONVOY_DEFENSE, d'ecarter la fissure faute de type.
func TestFissuresTauResoluesSurLeRepliDE(t *testing.T) {
	var raw rawWorldState
	if err := json.Unmarshal([]byte(sampleTau), &raw); err != nil {
		t.Fatalf("charge utile illisible: %v", err)
	}

	// Tables WFCD telles qu'au 2026-12-11 : sans aucune entree Tau.
	tb := &tables{
		nodes:    map[string]Node{"SolNode232": {Value: "Tuvul Commons (Zariman)", Type: "Void Cascade"}},
		missions: map[string]string{"MT_VOID_CASCADE": "Void Cascade", "MT_SURVIVAL": "Survival"},
	}
	tb.addMissing()

	data, err := convertFissures(&raw, tb)
	if err != nil {
		t.Fatal(err)
	}
	var out []outFissure
	if err := json.Unmarshal(data, &out); err != nil {
		t.Fatal(err)
	}

	want := map[string][2]string{
		"tau-cascade":  {"Void Cascade (Fornax)", "Void Cascade"},
		"tau-survival": {"Survival (Fornax)", "Survival"},
		"tau-harvest":  {"Basalt (Perita)", "Harvest"},
	}
	if len(out) != len(want) {
		t.Fatalf("%d fissures rendues, %d attendues: %+v", len(out), len(want), out)
	}
	for _, f := range out {
		w := want[f.ID]
		if f.Node != w[0] || f.MissionType != w[1] {
			t.Errorf("%s: obtenu %q / %q, attendu %q / %q", f.ID, f.Node, f.MissionType, w[0], w[1])
		}
	}
}

// Tables WFCD du 2026-12-16 : TauNode155 nomme a tort Silica, Harvest nomme
// Convoy. Les corrections priment, l'ennemi de WFCD est garde, et aucun autre
// node n'est touche.
func TestCorrectionsTauPrimentSurWFCD(t *testing.T) {
	tb := &tables{
		nodes: map[string]Node{
			"TauNode155": {Value: "Silica (Perita)", Enemy: "Sump Dazannah", Type: "Engineer Defense"},
			"TauNode156": {Value: "Basalt (Perita)", Enemy: "Sump Dazannah", Type: "Convoy"},
			"SolNode232": {Value: "Tuvul Commons (Zariman)", Type: "Void Cascade"},
		},
		missions: map[string]string{"MT_CONVOY_DEFENSE": "Convoy", "MT_DEFENSE": "Defense"},
	}
	tb.addMissing()

	if n := tb.nodes["TauNode155"]; n.Value != "Coral (Perita)" || n.Type != "Defense" || n.Enemy != "Sump Dazannah" {
		t.Errorf("TauNode155 non corrige: %+v", n)
	}
	if n := tb.nodes["TauNode156"]; n.Value != "Basalt (Perita)" || n.Type != "Harvest" {
		t.Errorf("TauNode156 non corrige: %+v", n)
	}
	if got := tb.missions["MT_CONVOY_DEFENSE"]; got != "Harvest" {
		t.Errorf("MT_CONVOY_DEFENSE = %q, attendu Harvest", got)
	}
	if got := tb.nodes["SolNode232"].Value; got != "Tuvul Commons (Zariman)" {
		t.Errorf("node hors Tau modifie: %q", got)
	}
	for _, v := range tb.missions {
		if v == "Convoy" {
			t.Error("libelle Convoy encore present dans les types")
		}
	}
}

// Sortie brute de warframestat le 2026-12-11 pour ces memes fissures.
func TestCanonicalFissureCorrigeWarframestat(t *testing.T) {
	cases := []struct{ node, mt, wantNode, wantMT string }{
		{"TauNode104", "Void Cascade", "Void Cascade (Fornax)", "Void Cascade"},
		{"TauNode124", "Survival", "Survival (Fornax)", "Survival"},
		{"TauNode156", "Convoy_defense", "Basalt (Perita)", "Harvest"},
		{"TauNode155", "Defense", "Coral (Perita)", "Defense"},
		// Noms deja resolus par warframestat avec les tables WFCD du 2026-12-16.
		{"Basalt (Perita)", "Convoy", "Basalt (Perita)", "Harvest"},
		{"Silica (Perita)", "Defense", "Coral (Perita)", "Defense"},
		// Le vrai Silica (Mobile Defense) garde son nom.
		{"Silica (Perita)", "Mobile Defense", "Silica (Perita)", "Mobile Defense"},
		{"Tuvul Commons (Zariman)", "Void Cascade", "Tuvul Commons (Zariman)", "Void Cascade"},
	}
	for _, c := range cases {
		n, mt := CanonicalFissure(c.node, c.mt)
		if n != c.wantNode || mt != c.wantMT {
			t.Errorf("CanonicalFissure(%q, %q) = %q, %q ; attendu %q, %q",
				c.node, c.mt, n, mt, c.wantNode, c.wantMT)
		}
	}
}

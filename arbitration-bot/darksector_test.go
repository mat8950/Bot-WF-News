package main

import (
	"strings"
	"testing"
)

func TestDarkSectorBonus(t *testing.T) {
	sechura := &Arbitration{NodeKey: "ClanNode24"}
	detail := sechura.darkSectorDetail()
	for _, want := range []string{"Fusils +25 %", "toutes armes +30 %", "ressources +35 %"} {
		if !strings.Contains(detail, want) {
			t.Errorf("%q absent de %q", want, detail)
		}
	}
	if got := sechura.darkSectorShort(); got != " · Fusils +25 %" {
		t.Errorf("ligne courte : %q", got)
	}
	hydron := &Arbitration{NodeKey: "SolNode195"}
	if hydron.darkSectorDetail() != "" || hydron.darkSectorShort() != "" {
		t.Error("un node hors Dark Sector ne doit afficher aucun bonus")
	}
	if len(darkSectorBonuses) != 26 {
		t.Errorf("%d nodes Dark Sector, 26 attendus", len(darkSectorBonuses))
	}
}

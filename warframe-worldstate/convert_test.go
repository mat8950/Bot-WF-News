package worldstate

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// Extrait reel du worldstate de Digital Extremes, releve le 2026-08-20 pendant
// la panne de warframestat. Une charge utile inventee ne prouverait rien du
// format reel — notamment le AttackerReward en tableau vide, qui a casse le
// decodage a la premiere execution.
const sample = `{
  "Time": 1787254479,
  "ActiveMissions": [
    {"_id":{"$oid":"aaa1"},"Node":"SolNode62","MissionType":"MT_EXTERMINATION","Modifier":"VoidT3","Hard":true,
     "Activation":{"$date":{"$numberLong":"1787249882369"}},"Expiry":{"$date":{"$numberLong":"4102444800000"}}},
    {"_id":{"$oid":"aaa2"},"Node":"SolNode230","MissionType":"MT_CORRUPTION","Modifier":"VoidT6",
     "Activation":{"$date":{"$numberLong":"1787249882369"}},"Expiry":{"$date":{"$numberLong":"4102444800000"}}}
  ],
  "Invasions": [
    {"_id":{"$oid":"bbb1"},"Faction":"FC_CORPUS","DefenderFaction":"FC_GRINEER","Node":"SolNode62",
     "Count":21831,"Goal":46000,"LocTag":"/Lotus/Language/Menu/CorpusInvasionGeneric","Completed":false,
     "Activation":{"$date":{"$numberLong":"1787249882369"}},
     "AttackerReward":[],
     "DefenderReward":{"countedItems":[{"ItemType":"/Lotus/Types/Recipes/Weapons/KarakWraithBlueprint","ItemCount":1}]}}
  ],
  "LiteSorties": [
    {"_id":{"$oid":"ccc1"},"Boss":"SORTIE_BOSS_AMAR","Reward":"/Lotus/Types/Game/MissionDecks/ArchonSortieRewards",
     "Activation":{"$date":{"$numberLong":"1786924800000"}},"Expiry":{"$date":{"$numberLong":"4102444800000"}},
     "Missions":[{"missionType":"MT_EXTERMINATION","node":"SolNode62"},
                 {"missionType":"MT_EXCAVATE","node":"SolNode230"},
                 {"missionType":"MT_ASSASSINATION","node":"SolNode62"}]}
  ],
  "Events": [
    {"_id":{"$oid":"ddd1"},"Prop":"https://www.warframe.com/patch-notes","Priority":true,
     "Messages":[{"LanguageCode":"en","Message":"Amir's Shockwave: Hotfix 43.5.4"},
                 {"LanguageCode":"fr","Message":"ignore"}]},
    {"_id":{"$oid":"ddd2"},"Prop":"https://discord.gg/x",
     "Messages":[{"LanguageCode":"en","Message":"/Lotus/Language/CommunityMessages/JoinDiscord"}]}
  ],
  "VoidTraders": [
    {"_id":{"$oid":"eee1"},"Character":"Baro'Ki Teel","Node":"SolNode62",
     "Activation":{"$date":{"$numberLong":"4102444800000"}},"Expiry":{"$date":{"$numberLong":"4102444800000"}}}
  ]
}`

func testTables() *tables {
	return &tables{
		nodes: map[string]Node{
			"SolNode62":  {Value: "Neso (Neptune)", Enemy: "Corpus", Type: "Extermination"},
			"SolNode230": {Value: "Everview Arc (Zariman)", Enemy: "Crossfire", Type: "Void Flood"},
		},
		missions: map[string]string{
			"MT_EXTERMINATION": "Extermination",
			"MT_CORRUPTION":    "Void Flood",
			"MT_EXCAVATE":      "Excavation",
			"MT_ASSASSINATION": "Assassination",
		},
		sortie: &sortieTable{Bosses: map[string]sortieBoss{
			"SORTIE_BOSS_AMAR": {Name: "Archon Amar", Faction: "Narmer"},
		}},
	}
}

func mustRaw(t *testing.T) *rawWorldState {
	t.Helper()
	var raw rawWorldState
	if err := json.Unmarshal([]byte(sample), &raw); err != nil {
		t.Fatalf("charge utile de reference illisible: %v", err)
	}
	return &raw
}

// La propriete porteuse de tout le repli : l'identifiant traverse la conversion
// sans etre transforme. Verifiee dans WorldStateObject.ts du parseur WFCD, puis
// confirmee sur les donnees reelles (18 news et 11 invasions en commun sur 18
// et 11). Si elle cassait, chaque bascule de source reposterait tout le contenu
// en cours.
func TestIdentifiantsPreservesPourLaDeduplication(t *testing.T) {
	raw := mustRaw(t)
	tb := testTables()

	data, err := convertFissures(raw, tb)
	if err != nil {
		t.Fatal(err)
	}
	var fissures []outFissure
	json.Unmarshal(data, &fissures)
	if len(fissures) != 2 || fissures[0].ID != "aaa1" {
		t.Errorf("identifiant de fissure altere: %+v", fissures)
	}

	data, err = convertInvasions(raw, tb)
	if err != nil {
		t.Fatal(err)
	}
	var invasions []outInvasion
	json.Unmarshal(data, &invasions)
	if len(invasions) != 1 || invasions[0].ID != "bbb1" {
		t.Errorf("identifiant d'invasion altere: %+v", invasions)
	}
}

// Le tableau vide au lieu d'un objet a fait echouer le decodage du worldstate
// entier a la premiere execution, alors que 9 invasions sur 11 etaient dans ce
// cas. C'est-a-dire que le repli invasion serait tombe au moment precis ou on
// en avait besoin.
func TestRecompenseEnTableauVideNeCassePasLeDecodage(t *testing.T) {
	raw := mustRaw(t)

	data, err := convertInvasions(raw, testTables())
	if err != nil {
		t.Fatalf("le tableau vide doit etre tolere: %v", err)
	}

	var out []outInvasion
	json.Unmarshal(data, &out)
	if len(out) != 1 {
		t.Fatalf("1 invasion attendue, obtenu %d", len(out))
	}
	if len(out[0].Attacker.Reward.CountedItems) != 0 {
		t.Error("une recompense absente doit donner une liste vide, pas une invention")
	}
	if len(out[0].Defender.Reward.CountedItems) != 1 {
		t.Error("la recompense presente doit survivre")
	}
}

// Le filtre du bot invasion cherche des sous-chaines ("wraith", "vandal"...)
// dans rewardTypes. Sans nom d'objet exploitable, il ne matcherait jamais rien
// et le bot resterait muet en croyant n'avoir rien de valable a annoncer.
func TestRewardTypesAlimenteLeFiltreDuBot(t *testing.T) {
	data, err := convertInvasions(mustRaw(t), testTables())
	if err != nil {
		t.Fatal(err)
	}
	var out []outInvasion
	json.Unmarshal(data, &out)

	found := false
	for _, rt := range out[0].RewardTypes {
		if strings.Contains(rt, "wraith") {
			found = true
		}
	}
	if !found {
		t.Errorf("« wraith » introuvable dans %v — le filtre du bot serait aveugle", out[0].RewardTypes)
	}
}

// Reproduit le calcul de warframestat : la progression va de -Goal a +Goal.
// Verifie sur une invasion reelle (count 21831, goal 46000 -> 73,73 %).
func TestCompletionReproduitLeCalculDeWarframestat(t *testing.T) {
	got := invasionCompletion(21831, 46000)
	if got < 73.7 || got > 73.8 {
		t.Errorf("completion = %.2f, attendu ~73,73", got)
	}

	if invasionCompletion(0, 0) != 0 {
		t.Error("un objectif nul ne doit pas diviser par zero")
	}
	if v := invasionCompletion(-99999, 1000); v != 0 {
		t.Errorf("borne basse non respectee: %v", v)
	}
	if v := invasionCompletion(99999, 1000); v != 100 {
		t.Errorf("borne haute non respectee: %v", v)
	}
}

// Le vocabulaire doit etre celui de warframestat, sinon les configurations des
// bots (watched_mission_types, roles par type) ne matchent plus rien.
func TestVocabulaireIdentiqueAWarframestat(t *testing.T) {
	data, _ := convertFissures(mustRaw(t), testTables())
	var out []outFissure
	json.Unmarshal(data, &out)

	if out[0].MissionType != "Extermination" || out[0].Tier != "Neo" {
		t.Errorf("fissure 1: %q / %q", out[0].MissionType, out[0].Tier)
	}
	// Le piege serait de deriver le libelle de la cle brute : MT_CORRUPTION
	// donnerait « Corruption », un type qui n'existe pas.
	if out[1].MissionType != "Void Flood" || out[1].Tier != "Omnia" {
		t.Errorf("fissure 2: %q / %q", out[1].MissionType, out[1].Tier)
	}
	if out[0].Node != "Neso (Neptune)" {
		t.Errorf("node non resolu: %q", out[0].Node)
	}
}

func TestArchonHuntTraduitBossEtMissions(t *testing.T) {
	data, err := convertArchonHunt(mustRaw(t), testTables())
	if err != nil {
		t.Fatal(err)
	}
	var a outArchonHunt
	json.Unmarshal(data, &a)

	if a.Boss != "Archon Amar" {
		t.Errorf("boss %q, attendu « Archon Amar » (le bot retire ensuite le prefixe)", a.Boss)
	}
	if a.Faction != "Narmer" {
		t.Errorf("faction %q", a.Faction)
	}
	if len(a.Missions) != 3 {
		t.Fatalf("3 missions attendues, obtenu %d", len(a.Missions))
	}
	// warframestat a cesse de publier `active`, ce qui a laisse le bot archon
	// muet pendant des mois. On le recalcule ici.
	if !a.Active {
		t.Error("une chasse en cours doit ressortir active")
	}
	if a.RewardPool != "Archon Sortie Rewards" {
		t.Errorf("rewardPool %q", a.RewardPool)
	}
}

// Un message qui n'est qu'une cle de localisation ne doit pas etre affiche tel
// quel : un chemin interne dans Discord est pire qu'une actualite manquante.
func TestNewsEcarteLesClesDeLocalisation(t *testing.T) {
	data, err := convertNews(mustRaw(t))
	if err != nil {
		t.Fatal(err)
	}
	var out []outNews
	json.Unmarshal(data, &out)

	if len(out) != 1 {
		t.Fatalf("1 actualite lisible attendue, obtenu %d: %+v", len(out), out)
	}
	if out[0].Message != "Amir's Shockwave: Hotfix 43.5.4" {
		t.Errorf("message %q", out[0].Message)
	}
	if out[0].Link == "" {
		t.Error("le lien doit survivre: c'est lui qui mene aux notes de version")
	}
}

func TestHumaniseDecoupeLesCheminsInternes(t *testing.T) {
	cases := map[string]string{
		"/Lotus/Types/Recipes/Weapons/KarakWraithBlueprint": "Karak Wraith Blueprint",
		"/Lotus/Language/Menu/CorpusInvasionGeneric":        "Corpus Invasion Generic",
		"/Lotus/Types/Game/MissionDecks/SortieRewards":      "Sortie Rewards",
		"":                    "",
		"DeraVandalBlueprint": "Dera Vandal Blueprint",
	}
	for in, want := range cases {
		if got := humanise(in); got != want {
			t.Errorf("humanise(%q) = %q, attendu %q", in, got, want)
		}
	}
}

// Un worldstate ampute doit produire une erreur franche. Le traiter comme
// « zero contenu » remplacerait une panne par un silence — exactement le mode
// de defaillance que ce module existe pour supprimer.
func TestWorldstateAmputeProduitUneErreur(t *testing.T) {
	var vide rawWorldState
	tb := testTables()

	if _, err := convertFissures(&vide, tb); err == nil {
		t.Error("un worldstate sans ActiveMissions doit etre une erreur")
	}
	if _, err := convertArchonHunt(&vide, tb); err == nil {
		t.Error("un worldstate sans LiteSorties doit etre une erreur")
	}
	if _, err := convertNews(&vide); err == nil {
		t.Error("un worldstate sans Events doit etre une erreur")
	}

	// Zero invasion est en revanche un etat legitime du jeu.
	if _, err := convertInvasions(&vide, tb); err != nil {
		t.Errorf("zero invasion est normal, pas une erreur: %v", err)
	}
}

// Extrait reel du worldstate de Digital Extremes, releve le 2026-11-29 a 17:13
// UTC. La fissure Void Cascade est celle que le bot a bien annoncee ce jour-la
// (meme identifiant cote warframestat), la tempete du Vide et les recompenses
// d'invasion sont celles qui sortaient mal du repli.
const sample20261129 = `{
  "Time": 1795972400,
  "ActiveMissions": [
    {"_id":{"$oid":"6b0c5923af9cb41d55457492"},"Region":22,"Seed":40439,
     "Activation":{"$date":{"$numberLong":"1795971363108"}},"Expiry":{"$date":{"$numberLong":"1795975024950"}},
     "Node":"SolNode232","MissionType":"MT_VOID_CASCADE","Modifier":"VoidT6","Hard":true}
  ],
  "VoidStorms": [
    {"_id":{"$oid":"6b0c4753697a9bdefd60cbe2"},"Node":"CrewBattleNode519",
     "Activation":{"$date":{"$numberLong":"1795969203351"}},"Expiry":{"$date":{"$numberLong":"1795974603351"}},
     "ActiveMissionTier":"VoidT1"}
  ],
  "Invasions": [
    {"_id":{"$oid":"6b0b70de5653cb192a454020"},"Faction":"FC_GRINEER","DefenderFaction":"FC_CORPUS","Node":"SolNode62",
     "Count":0,"Goal":30000,"Completed":false,"Activation":{"$date":{"$numberLong":"1795900000000"}},
     "AttackerReward":[],
     "DefenderReward":{"countedItems":[{"ItemType":"/Lotus/Types/Items/Research/EnergyComponent","ItemCount":3}]}},
    {"_id":{"$oid":"6b0a6a5ef1d2471cf9a81388"},"Faction":"FC_CORPUS","DefenderFaction":"FC_GRINEER","Node":"SolNode62",
     "Count":0,"Goal":30000,"Completed":false,"Activation":{"$date":{"$numberLong":"1795900000000"}},
     "AttackerReward":[],
     "DefenderReward":{"countedItems":[{"ItemType":"/Lotus/Types/Items/Research/ChemComponent","ItemCount":3}]}},
    {"_id":{"$oid":"6b0bd34e08769fc4beaa9aa6"},"Faction":"FC_INFESTATION","DefenderFaction":"FC_CORPUS","Node":"SolNode62",
     "Count":0,"Goal":30000,"Completed":false,"Activation":{"$date":{"$numberLong":"1795900000000"}},
     "AttackerReward":[],
     "DefenderReward":{"countedItems":[{"ItemType":"/Lotus/Types/Items/Research/BioComponent","ItemCount":1}]}},
    {"_id":{"$oid":"6b0b54bede7c3dad1783bb87"},"Faction":"FC_GRINEER","DefenderFaction":"FC_CORPUS","Node":"SolNode62",
     "Count":0,"Goal":30000,"Completed":false,"Activation":{"$date":{"$numberLong":"1795900000000"}},
     "AttackerReward":{"countedItems":[{"ItemType":"/Lotus/Types/Recipes/Components/UtilityUnlockerBlueprint","ItemCount":1}]},
     "DefenderReward":{"countedItems":[{"ItemType":"/Lotus/Types/Recipes/Components/OrokinReactorBlueprint","ItemCount":1}]}},
    {"_id":{"$oid":"6b0b55ea15c3043db297793d"},"Faction":"FC_INFESTATION","DefenderFaction":"FC_GRINEER","Node":"SolNode62",
     "Count":0,"Goal":30000,"Completed":false,"Activation":{"$date":{"$numberLong":"1795900000000"}},
     "AttackerReward":[],
     "DefenderReward":{"countedItems":[{"ItemType":"/Lotus/Types/Items/MiscItems/InfestedAladCoordinate","ItemCount":1}]}}
  ]
}`

func tables20261129() *tables {
	return &tables{
		nodes: map[string]Node{
			"SolNode232":        {Value: "Tuvul Commons (Zariman)", Enemy: "Crossfire", Type: "Void Cascade"},
			"CrewBattleNode519": {Value: "Korm's Belt (Earth)", Enemy: "Grineer", Type: "Skirmish"},
			"SolNode62":         {Value: "Neso (Neptune)", Enemy: "Corpus", Type: "Extermination"},
		},
		missions: map[string]string{"MT_VOID_CASCADE": "Void Cascade"},
	}
}

func raw20261129(t *testing.T) *rawWorldState {
	t.Helper()
	var raw rawWorldState
	if err := json.Unmarshal([]byte(sample20261129), &raw); err != nil {
		t.Fatalf("charge utile du 2026-11-29 illisible: %v", err)
	}
	return &raw
}

// La question posee le 2026-11-29 : les fissures Void Cascade sont-elles bien
// prises en compte ? Le filtre du bot fissures compare le type en egalite
// stricte avec watched_mission_types et le node en sous-chaine avec
// watched_nodes : le repli doit donc rendre exactement les libelles de
// warframestat, y compris quand la table missionTypes est indisponible.
func TestVoidCascadeTraduiteCommeWarframestat(t *testing.T) {
	for name, tb := range map[string]*tables{
		"table missionTypes presente": tables20261129(),
		"table missionTypes absente": func() *tables {
			tb := tables20261129()
			tb.missions = map[string]string{}
			return tb
		}(),
	} {
		t.Run(name, func(t *testing.T) {
			data, err := convertFissures(raw20261129(t), tb)
			if err != nil {
				t.Fatal(err)
			}
			var out []outFissure
			json.Unmarshal(data, &out)

			var cascade *outFissure
			for i := range out {
				if out[i].ID == "6b0c5923af9cb41d55457492" {
					cascade = &out[i]
				}
			}
			if cascade == nil {
				t.Fatalf("fissure Void Cascade absente: %+v", out)
			}
			if cascade.MissionType != "Void Cascade" || cascade.Node != "Tuvul Commons (Zariman)" ||
				cascade.Tier != "Omnia" || !cascade.IsHard || cascade.IsStorm {
				t.Errorf("Void Cascade mal traduite: %+v", *cascade)
			}
		})
	}
}

// warframestat sert les tempetes du Vide dans /pc/fissures (isStorm: true).
// Le repli ne les decodait pas du tout : le champ IsStorm de convertFissures
// etait du code mort.
func TestTempetesDuVideIncluses(t *testing.T) {
	data, err := convertFissures(raw20261129(t), tables20261129())
	if err != nil {
		t.Fatal(err)
	}
	var out []outFissure
	json.Unmarshal(data, &out)

	if len(out) != 2 {
		t.Fatalf("1 fissure + 1 tempete attendues, obtenu %d: %+v", len(out), out)
	}
	storm := out[1]
	if storm.ID != "6b0c4753697a9bdefd60cbe2" || !storm.IsStorm || storm.IsHard {
		t.Errorf("tempete mal marquee: %+v", storm)
	}
	// Libelles releves le meme jour sur warframestat pour cet identifiant.
	if storm.Node != "Korm's Belt (Earth)" || storm.MissionType != "Skirmish" || storm.Tier != "Lith" {
		t.Errorf("tempete mal traduite: %+v", storm)
	}
}

// Avant la table itemNames, ces invasions sortaient du repli en « Energy
// Component », « Chem Component »... : aucun mot-cle du bot invasion ne
// matchait, l'invasion etait ignoree et son role jamais mentionne.
func TestRecompensesDInvasionAuxNomsDeWarframestat(t *testing.T) {
	data, err := convertInvasions(raw20261129(t), tables20261129())
	if err != nil {
		t.Fatal(err)
	}
	var out []outInvasion
	json.Unmarshal(data, &out)

	// Libelles et mots-cles releves sur warframestat pour les memes identifiants.
	want := map[string]struct{ name, keyword string }{
		"6b0b70de5653cb192a454020": {"Fieldron", "fieldron"},
		"6b0a6a5ef1d2471cf9a81388": {"Detonite Injector", "detonite"},
		"6b0bd34e08769fc4beaa9aa6": {"Mutagen Mass", "mutagen"},
		"6b0b55ea15c3043db297793d": {"Mutalist Alad V Nav Coordinate", "nav coordinate"},
	}
	for _, inv := range out {
		if inv.ID == "6b0b54bede7c3dad1783bb87" {
			// Exilus d'un cote, Reactor de l'autre : les deux doivent etre lisibles.
			got := inv.Attacker.Reward.CountedItems[0].Type + " / " + inv.Defender.Reward.CountedItems[0].Type
			if got != "Exilus Adapter Blueprint / Orokin Reactor Blueprint" {
				t.Errorf("exilus/reactor: %q", got)
			}
			continue
		}
		w, ok := want[inv.ID]
		if !ok {
			continue
		}
		if got := inv.Defender.Reward.CountedItems[0].Type; got != w.name {
			t.Errorf("%s: nom %q, attendu %q", inv.ID, got, w.name)
		}
		found := false
		for _, rt := range inv.RewardTypes {
			if strings.Contains(rt, w.keyword) {
				found = true
			}
		}
		if !found {
			t.Errorf("%s: mot-cle %q absent de %v — le filtre du bot serait aveugle", inv.ID, w.keyword, inv.RewardTypes)
		}
	}
}

func TestItemNameRetombeSurHumanise(t *testing.T) {
	cases := map[string]string{
		"/Lotus/Types/Items/Research/EnergyComponent":                      "Fieldron",
		"/Lotus/StoreItems/Types/Items/Research/EnergyComponent":           "Fieldron",
		"/Lotus/Types/Recipes/Weapons/WeaponParts/GrineerCombatKnifeHilt":  "Sheev Hilt",
		"/Lotus/Types/Recipes/Weapons/WeaponParts/TwinVipersWraithBarrel":  "Twin Vipers Wraith Barrel",
		"/Lotus/Types/Recipes/Weapons/WeaponParts/SnipetronVandalReceiver": "Snipetron Vandal Receiver",
	}
	for in, want := range cases {
		if got := itemName(in); got != want {
			t.Errorf("itemName(%q) = %q, attendu %q", in, got, want)
		}
	}
}

// Digital Extremes publie « Baro'Ki Teel ». Le journal du bot Baro alternait
// les deux orthographes selon la source, et l'annonce en repli aurait porte le
// nom brut.
func TestNomDuMarchandDuVide(t *testing.T) {
	data, err := convertVoidTrader(mustRaw(t), testTables())
	if err != nil {
		t.Fatal(err)
	}
	var v outVoidTrader
	json.Unmarshal(data, &v)
	if v.Character != "Baro Ki'Teer" {
		t.Errorf("character %q, attendu « Baro Ki'Teer »", v.Character)
	}
}

func TestDureeLisible(t *testing.T) {
	cases := map[string]string{
		"45s":    "45 s",
		"23m":    "23 min",
		"2h5m":   "2 h 05",
		"25h30m": "25 h 30",
	}
	for in_, want := range cases {
		d, err := time.ParseDuration(in_)
		if err != nil {
			t.Fatalf("duree %q: %v", in_, err)
		}
		if got := RoundedAge(d); got != want {
			t.Errorf("RoundedAge(%s) = %q, attendu %q", in_, got, want)
		}
		// Une duree negative (horloge en avance) doit se lire pareil.
		if got := RoundedAge(-d); got != want {
			t.Errorf("RoundedAge(-%s) = %q, attendu %q", in_, got, want)
		}
	}
}

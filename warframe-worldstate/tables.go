package worldstate

// Tables de correspondance.
//
// Le worldstate brut ne parle qu'en cles internes : SolNode211, MT_EXTERMINATION,
// FC_GRINEER, SORTIE_BOSS_AMAR. Ces tables les traduisent dans le vocabulaire
// exact de warframestat — celui dans lequel les configurations des bots sont
// ecrites (watched_mission_types, roles par recompense, tiers d'arbitrage).
//
// Elles viennent de WFCD/warframe-worldstate-data (licence MIT), le meme depot
// qui alimente le bot arbitrage.

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

const (
	solNodesURL     = "https://raw.githubusercontent.com/WFCD/warframe-worldstate-data/master/data/solNodes.json"
	missionTypesURL = "https://raw.githubusercontent.com/WFCD/warframe-worldstate-data/master/data/missionTypes.json"
	sortieDataURL   = "https://raw.githubusercontent.com/WFCD/warframe-worldstate-data/master/data/sortieData.json"
)

// Node est une entree de la table des nodes.
type Node struct {
	Value string `json:"value"`
	Enemy string `json:"enemy"`
	Type  string `json:"type"`
}

type namedValue struct {
	Value string `json:"value"`
}

type sortieBoss struct {
	Name    string `json:"name"`
	Faction string `json:"faction"`
}

type sortieTable struct {
	ModifierTypes        map[string]string     `json:"modifierTypes"`
	ModifierDescriptions map[string]string     `json:"modifierDescriptions"`
	Bosses               map[string]sortieBoss `json:"bosses"`
}

type tables struct {
	nodes    map[string]Node
	missions map[string]string
	sortie   *sortieTable
}

// fissureTiers traduit le Modifier des fissures. Table figee volontairement
// plutot que telechargee : six entrees stables, et une dependance reseau de
// moins sur un chemin de repli qui doit justement marcher quand le reseau va
// mal. Valeurs relevees dans data/fissureModifiers.json le 2026-08-20.
var fissureTiers = map[string]string{
	"VoidT1": "Lith",
	"VoidT2": "Meso",
	"VoidT3": "Neo",
	"VoidT4": "Axi",
	"VoidT5": "Requiem",
	"VoidT6": "Omnia",
}

// factions : dix entrees, stables, releveees dans data/factionsData.json le
// 2026-08-20. Figees pour la meme raison que les paliers de fissure.
var factions = map[string]string{
	"FC_CORPUS":      "Corpus",
	"FC_CORRUPTED":   "Corrupted",
	"FC_GRINEER":     "Grineer",
	"FC_INFESTATION": "Infested",
	"FC_OROKIN":      "Orokin",
	"FC_SENTIENT":    "Sentient",
	"FC_MITW":        "Man in the Wall",
	"FC_NARMER":      "Narmer",
	"FC_SCALDRA":     "Scaldra",
	"FC_TECHROT":     "Techrot",
}

// tauNodes et tauMissionTypes fixent le vocabulaire des missions du systeme
// Tau (Fornax, Perita). Historique :
//   - 2026-12-11 : DE les publie en fissures, WFCD ne les connait pas. Sans
//     table, warframestat comme le repli DE rendent la cle brute
//     (« TauNode104 », « Convoy_defense ») et rien ne matche.
//   - 2026-12-16 : WFCD les ajoute, mais nomme TauNode155 « Silica (Perita) »
//     et MT_CONVOY_DEFENSE « Convoy ». L'export public officiel DE
//     (ExportRegions_en.json : name, systemName, missionIndex) dit Coral pour
//     TauNode155 (index Defense ; Silica est TauNode154, Mobile Defense), et le
//     jeu affiche Harvest.
//
// Ces entrees sont donc des corrections : elles priment sur WFCD. Seuls les
// nodes vus en fissure y figurent.
var tauNodes = map[string]Node{
	"TauNode104": {Value: "Void Cascade (Fornax)", Type: "Void Cascade"},
	"TauNode124": {Value: "Survival (Fornax)", Type: "Survival"},
	"TauNode155": {Value: "Coral (Perita)", Type: "Defense"},
	"TauNode156": {Value: "Basalt (Perita)", Type: "Harvest"},
}

var tauMissionTypes = map[string]string{
	"MT_CONVOY_DEFENSE": "Harvest",
}

// missionTypeAliases ramene a « Harvest » les libelles du meme type :
// « Convoy_defense » est ce que fabrique warframestat sans table (prefixe
// MT_ retire, majuscule), « Convoy » celui de WFCD depuis le 2026-12-16.
var missionTypeAliases = map[string]string{
	"Convoy_defense": "Harvest",
	"Convoy":         "Harvest",
}

// wrongNodeNames corrige un nom deja resolu par warframestat avec l'erreur de
// WFCD. La paire (nom, type) est exigee : le vrai Silica (TauNode154) est une
// Mobile Defense et doit garder son nom.
var wrongNodeNames = map[[2]string]string{
	{"Silica (Perita)", "Defense"}: "Coral (Perita)",
}

// addMissing applique les corrections Tau aux tables chargees : nodes et types
// Tau imposes (l'ennemi de WFCD est garde), libelles alias renommes partout.
// Idempotent, appele a chaque loadTables.
func (t *tables) addMissing() {
	if t.nodes != nil {
		for k, n := range tauNodes {
			if n.Enemy == "" {
				n.Enemy = t.nodes[k].Enemy
			}
			t.nodes[k] = n
		}
		for k, n := range t.nodes {
			if v, ok := missionTypeAliases[n.Type]; ok {
				n.Type = v
				t.nodes[k] = n
			}
		}
	}
	if t.missions != nil {
		for k, v := range t.missions {
			if a, ok := missionTypeAliases[v]; ok {
				t.missions[k] = a
			}
		}
		for k, v := range tauMissionTypes {
			t.missions[k] = v
		}
	}
}

// CanonicalFissure corrige un node et un type de mission tels que les sert
// warframestat (cle brute, ou nom deja resolu par WFCD), pour qu'ils parlent le
// meme vocabulaire que le repli DE et que la configuration.
func CanonicalFissure(node, missionType string) (string, string) {
	if n, ok := tauNodes[node]; ok {
		node = n.Value
	}
	if v, ok := tauMissionTypes[missionType]; ok {
		missionType = v
	} else if v, ok := missionTypeAliases[missionType]; ok {
		missionType = v
	}
	if v, ok := wrongNodeNames[[2]string{node, missionType}]; ok {
		node = v
	}
	return node, missionType
}

// loadTables ne charge que ce dont le Kind demande a besoin : une table
// inutilisee est une dependance reseau gratuite sur un chemin de secours.
func (c *Client) loadTables(ctx context.Context, kind Kind) (*tables, error) {
	if c.tables == nil {
		c.tables = &tables{}
	}
	t := c.tables

	needsNodes := kind != KindNews
	needsMissions := kind == KindFissures || kind == KindArchonHunt || kind == KindSortie
	needsSortie := kind == KindSortie || kind == KindArchonHunt

	if needsNodes && t.nodes == nil {
		body, err := c.fetchWithCache(ctx, solNodesURL, "sol_nodes.json", func(b []byte) error {
			var m map[string]Node
			if err := json.Unmarshal(b, &m); err != nil {
				return err
			}
			// Une table amputee est pire qu'absente : elle laisserait passer du
			// contenu etiquete avec une cle brute en guise de nom de node.
			if len(m) < 100 {
				return fmt.Errorf("table de nodes suspecte (%d entrees)", len(m))
			}
			return nil
		})
		if err != nil {
			return nil, fmt.Errorf("table des nodes: %w", err)
		}
		if err := json.Unmarshal(body, &t.nodes); err != nil {
			return nil, fmt.Errorf("table des nodes illisible: %w", err)
		}
	}

	if needsMissions && t.missions == nil {
		body, err := c.fetchWithCache(ctx, missionTypesURL, "mission_types.json", func(b []byte) error {
			var m map[string]namedValue
			if err := json.Unmarshal(b, &m); err != nil {
				return err
			}
			if len(m) < 10 {
				return fmt.Errorf("table des types suspecte (%d entrees)", len(m))
			}
			return nil
		})
		if err != nil {
			// Table optionnelle : le type du node fait un repli acceptable. On
			// degrade au lieu d'abandonner.
			logf("table missionTypes indisponible, repli sur le type du node: %v", err)
			t.missions = map[string]string{}
		} else {
			var m map[string]namedValue
			if err := json.Unmarshal(body, &m); err != nil {
				return nil, fmt.Errorf("table des types illisible: %w", err)
			}
			t.missions = make(map[string]string, len(m))
			for k, v := range m {
				t.missions[k] = v.Value
			}
		}
	}

	t.addMissing()

	if needsSortie && t.sortie == nil {
		body, err := c.fetchWithCache(ctx, sortieDataURL, "sortie_data.json", func(b []byte) error {
			var s sortieTable
			if err := json.Unmarshal(b, &s); err != nil {
				return err
			}
			if len(s.Bosses) == 0 {
				return fmt.Errorf("table des sorties sans boss")
			}
			return nil
		})
		if err != nil {
			return nil, fmt.Errorf("table des sorties: %w", err)
		}
		var s sortieTable
		if err := json.Unmarshal(body, &s); err != nil {
			return nil, fmt.Errorf("table des sorties illisible: %w", err)
		}
		t.sortie = &s
	}

	return t, nil
}

// node resout une cle de node. Une cle inconnue est rendue telle quelle, jamais
// devinee : elle ne matchera aucun filtre, ce qui est le comportement voulu —
// mieux vaut rater une notification que d'en produire une sur un node fantaisiste.
func (t *tables) node(key string) Node {
	if n, ok := t.nodes[key]; ok && n.Value != "" {
		return n
	}
	return Node{Value: key}
}

// missionType suit l'ordre du parseur WFCD (lib/models/Fissure.ts) : la cle
// MT_* d'abord, le type du node seulement en repli. C'est cet ordre qui donne
// le vocabulaire exact de watched_mission_types.
func (t *tables) missionType(key string, n Node) string {
	if key != "" {
		if v, ok := t.missions[key]; ok && v != "" {
			return v
		}
	}
	return n.Type
}

func faction(key string) string {
	if v, ok := factions[key]; ok {
		return v
	}
	return key
}

// humanise transforme un chemin interne en libelle lisible :
// "/Lotus/Types/Recipes/Weapons/KarakWraithBlueprint" -> "Karak Wraith Blueprint".
//
// Digital Extremes ne publie que ces chemins ; warframestat les traduit via une
// table de langues de plusieurs megaoctets. Le decoupage donne le meme resultat
// sur les noms d'objets, sans embarquer la table — et le decoupage est deja
// utilise ailleurs dans le projet (recompenses de clan du bot reset).
func humanise(path string) string {
	if path == "" {
		return ""
	}

	last := path
	if i := strings.LastIndex(path, "/"); i >= 0 {
		last = path[i+1:]
	}

	var b strings.Builder
	for i, r := range last {
		if i > 0 && r >= 'A' && r <= 'Z' {
			prev := rune(last[i-1])
			// Pas d'espace au milieu d'un sigle : "MK1Braton" ne doit pas
			// devenir "M K1 Braton".
			if !(prev >= 'A' && prev <= 'Z') {
				b.WriteRune(' ')
			}
		}
		b.WriteRune(r)
	}
	return strings.TrimSpace(b.String())
}

// itemNames corrige les objets dont le chemin interne ne ressemble pas au nom
// affiche en jeu. Pour eux, humanise produit un libelle faux qui ne contient
// plus le mot-cle attendu par le bot invasion (« fieldron », « detonite »,
// « mutagen », « exilus »...) : l'invasion etait ignoree tant que le repli
// etait actif, et le role correspondant n'etait jamais mentionne.
//
// Mesure du 2026-11-29 sur les deux sources : 6 invasions en cours sur 10
// tombaient dans ce cas (EnergyComponent x3, BioComponent x2, ChemComponent),
// plus l'Exilus d'une 7e. Les pieces Wraith/Vandal, Forma, Catalyst et Reactor
// sortent correctement de humanise et n'ont pas besoin d'entree.
//
// Valeurs relevees dans data/languages.json de WFCD, la table qu'utilise
// warframestat : ce sont donc exactement ses libelles. Cle = dernier segment
// du chemin, en minuscules (le jeu varie la casse et le prefixe StoreItems).
var itemNames = map[string]string{
	"energycomponent":          "Fieldron",
	"energyfragment":           "Fieldron Sample",
	"chemcomponent":            "Detonite Injector",
	"chemfragment":             "Detonite Ampule",
	"biocomponent":             "Mutagen Mass",
	"biofragment":              "Mutagen Sample",
	"utilityunlockerblueprint": "Exilus Adapter Blueprint",
	"utilityunlocker":          "Exilus Adapter",
	"infestedaladcoordinate":   "Mutalist Alad V Nav Coordinate",

	// La Sheev s'appelle GrineerCombatKnife en interne.
	"grineercombatknifeprint":           "Sheev Blueprint",
	"grineercombatknifesortieblueprint": "Sheev Blueprint",
	"grineercombatknifeblade":           "Sheev Blade",
	"grineercombatknifehandle":          "Sheev Handle",
	"grineercombatknifeheatsink":        "Sheev Heatsink",
	"grineercombatknifehilt":            "Sheev Hilt",
}

// itemName rend le nom affiche d'un objet : la table quand elle le connait,
// le decoupage de humanise sinon.
func itemName(path string) string {
	last := path
	if i := strings.LastIndex(path, "/"); i >= 0 {
		last = path[i+1:]
	}
	if name, ok := itemNames[strings.ToLower(last)]; ok {
		return name
	}
	return humanise(path)
}

// traderName corrige le nom brut du marchand du Vide. Digital Extremes publie
// « Baro'Ki Teel » ; warframestat (et le jeu) affichent « Baro Ki'Teer ». Le
// parseur WFCD fait exactement ce remplacement.
func traderName(raw string) string {
	return strings.ReplaceAll(raw, "Baro'Ki Teel", "Baro Ki'Teer")
}

// Nodes et MissionTypes exposent les tables aux bots qui en ont besoin
// au-dela de la traduction — le bot fissures s'en sert pour valider sa
// configuration au demarrage et signaler les entrees qui ne matcheront jamais.
func (c *Client) Nodes(ctx context.Context) (map[string]Node, error) {
	t, err := c.loadTables(ctx, KindFissures)
	if err != nil {
		return nil, err
	}
	return t.nodes, nil
}

func (c *Client) MissionTypes(ctx context.Context) (map[string]string, error) {
	t, err := c.loadTables(ctx, KindFissures)
	if err != nil {
		return nil, err
	}
	return t.missions, nil
}

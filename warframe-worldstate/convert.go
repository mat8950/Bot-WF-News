package worldstate

// Traduction du worldstate brut vers la forme servie par warframestat.
//
// Chaque bot garde ses propres structures et ses propres filtres : le module
// produit le JSON qu'ils decodent deja. Une bascule de source ne traverse donc
// aucune logique metier, et le risque de regression reste confine ici.

import (
	"fmt"
	"strings"
	"time"
)

func convert(kind Kind, raw *rawWorldState, t *tables) ([]byte, error) {
	switch kind {
	case KindFissures:
		return convertFissures(raw, t)
	case KindInvasions:
		return convertInvasions(raw, t)
	case KindArchonHunt:
		return convertArchonHunt(raw, t)
	case KindNews:
		return convertNews(raw)
	case KindSortie:
		return convertSortie(raw, t)
	case KindVoidTrader:
		return convertVoidTrader(raw, t)
	default:
		return nil, fmt.Errorf("contenu non supporte par le repli: %q", kind)
	}
}

// --- Fissures ---------------------------------------------------------------

type outFissure struct {
	ID          string `json:"id"`
	Node        string `json:"node"`
	NodeKey     string `json:"nodeKey"`
	MissionType string `json:"missionType"`
	Enemy       string `json:"enemy"`
	Tier        string `json:"tier"`
	Activation  string `json:"activation"`
	Expiry      string `json:"expiry"`
	IsHard      bool   `json:"isHard"`
	IsStorm     bool   `json:"isStorm"`
}

func convertFissures(raw *rawWorldState, t *tables) ([]byte, error) {
	// Un worldstate sans ActiveMissions est soit un changement de schema, soit
	// une reponse tronquee. Dans les deux cas c'est une erreur, pas « zero
	// fissure » — sans quoi on remplacerait une panne par un silence.
	if len(raw.ActiveMissions) == 0 {
		return nil, fmt.Errorf("worldstate DE sans ActiveMissions (schema change ou reponse tronquee)")
	}

	// warframestat sert fissures et tempetes du Vide dans la meme liste ; on
	// fait de meme. Les tempetes n'ont pas de MissionType : le type vient alors
	// du node (« Skirmish », « Spy »...), comme chez warframestat.
	missions := make([]rawActiveMission, 0, len(raw.ActiveMissions)+len(raw.VoidStorms))
	missions = append(missions, raw.ActiveMissions...)
	missions = append(missions, raw.VoidStorms...)

	out := make([]outFissure, 0, len(missions))
	for _, m := range missions {
		id := m.ID.String()
		if id == "" {
			logf("fissure sans identifiant sur %s, ignoree", m.Node)
			continue
		}

		n := t.node(m.Node)
		missionType := t.missionType(m.MissionType, n)
		if missionType == "" {
			logf("fissure %s: type de mission irresolvable (%s), ignoree", m.Node, m.MissionType)
			continue
		}

		modifier := m.Modifier
		if modifier == "" {
			modifier = m.ActiveMissionTier
		}
		tier, ok := fissureTiers[modifier]
		if !ok {
			// Un palier inconnu est affiche tel quel, jamais devine : si un
			// VoidT7 apparait, on veut le voir passer, pas le voir mal etiquete.
			tier = modifier
		}

		out = append(out, outFissure{
			ID:          id,
			Node:        n.Value,
			NodeKey:     n.Value,
			MissionType: missionType,
			Enemy:       n.Enemy,
			Tier:        tier,
			Activation:  m.Activation.iso(),
			Expiry:      m.Expiry.iso(),
			IsHard:      m.Hard,
			IsStorm:     m.ActiveMissionTier != "",
		})
	}

	return marshal(out)
}

// --- Invasions --------------------------------------------------------------

type outItem struct {
	Count int    `json:"count"`
	Type  string `json:"type"`
	Key   string `json:"key"`
}

type outReward struct {
	Items        []outItem `json:"items"`
	CountedItems []outItem `json:"countedItems"`
	Credits      int       `json:"credits"`
	Thumbnail    string    `json:"thumbnail"`
	Color        int       `json:"color"`
}

type outFactionReward struct {
	Reward     outReward `json:"reward"`
	Faction    string    `json:"faction"`
	FactionKey string    `json:"factionKey"`
}

type outInvasion struct {
	ID            string           `json:"id"`
	Node          string           `json:"node"`
	NodeKey       string           `json:"nodeKey"`
	Desc          string           `json:"desc"`
	Attacker      outFactionReward `json:"attacker"`
	Defender      outFactionReward `json:"defender"`
	Activation    string           `json:"activation"`
	Count         int              `json:"count"`
	RequiredRuns  int              `json:"requiredRuns"`
	Completion    float64          `json:"completion"`
	Completed     bool             `json:"completed"`
	RewardTypes   []string         `json:"rewardTypes"`
	VSInfestation bool             `json:"vsInfestation"`
}

func convertInvasions(raw *rawWorldState, t *tables) ([]byte, error) {
	// Contrairement aux fissures, zero invasion est un etat legitime du jeu :
	// on ne le traite pas comme une erreur.
	out := make([]outInvasion, 0, len(raw.Invasions))

	for _, inv := range raw.Invasions {
		id := inv.ID.String()
		if id == "" {
			continue
		}
		n := t.node(inv.Node)

		attacker := convertReward(inv.AttackerReward, inv.Faction)
		defender := convertReward(inv.DefenderReward, inv.DefenderFaction)

		out = append(out, outInvasion{
			ID:            id,
			Node:          n.Value,
			NodeKey:       n.Value,
			Desc:          humanise(inv.LocTag),
			Attacker:      attacker,
			Defender:      defender,
			Activation:    inv.Activation.iso(),
			Count:         inv.Count,
			RequiredRuns:  inv.Goal,
			Completion:    invasionCompletion(inv.Count, inv.Goal),
			Completed:     inv.Completed,
			RewardTypes:   rewardTypes(attacker.Reward, defender.Reward),
			VSInfestation: inv.DefenderFaction == "FC_INFESTATION",
		})
	}

	return marshal(out)
}

func convertReward(r rawReward, factionKey string) outFactionReward {
	out := outFactionReward{
		Faction:    faction(factionKey),
		FactionKey: faction(factionKey),
		Reward:     outReward{Items: []outItem{}, CountedItems: []outItem{}, Credits: r.Credits},
	}

	for _, it := range r.CountedItems {
		name := itemName(it.ItemType)
		count := it.ItemCount
		if count == 0 {
			count = 1
		}
		out.Reward.CountedItems = append(out.Reward.CountedItems, outItem{Count: count, Type: name, Key: name})
	}
	for _, it := range r.Items {
		name := itemName(it)
		out.Reward.Items = append(out.Reward.Items, outItem{Count: 1, Type: name, Key: name})
	}

	return out
}

// invasionCompletion reproduit le calcul de warframestat. La progression va de
// -Goal (le defenseur gagne) a +Goal (l'attaquant gagne), d'ou le recentrage
// sur 0-100. Verifie sur une invasion reelle : count 21831, goal 46000,
// warframestat annoncait 73,73 %.
func invasionCompletion(count, goal int) float64 {
	if goal == 0 {
		return 0
	}
	pct := (float64(count) + float64(goal)) / (2 * float64(goal)) * 100
	if pct < 0 {
		return 0
	}
	if pct > 100 {
		return 100
	}
	return pct
}

// rewardTypes alimente le filtre du bot invasion, qui cherche des sous-chaines
// ("wraith", "vandal", "fieldron"...) dans cette liste. On y met le nom complet
// de chaque objet en minuscules : la recherche par sous-chaine donne alors
// exactement le meme verdict que les mots-cles de warframestat, sans avoir a
// maintenir une table de mots-cles qui divergerait avec le temps.
func rewardTypes(rewards ...outReward) []string {
	seen := map[string]bool{}
	var types []string

	for _, r := range rewards {
		for _, group := range [][]outItem{r.CountedItems, r.Items} {
			for _, it := range group {
				name := strings.ToLower(it.Type)
				if name == "" || seen[name] {
					continue
				}
				seen[name] = true
				types = append(types, name)
			}
		}
	}

	if len(types) == 0 {
		return []string{"other"}
	}
	return types
}

// --- Chasse aux Archontes ---------------------------------------------------

type outMission struct {
	Node             string `json:"node"`
	NodeKey          string `json:"nodeKey"`
	Type             string `json:"type"`
	TypeKey          string `json:"typeKey"`
	Nightmare        bool   `json:"nightmare"`
	ArchwingRequired bool   `json:"archwingRequired"`
}

type outArchonHunt struct {
	ID          string       `json:"id"`
	Activation  string       `json:"activation"`
	Expiry      string       `json:"expiry"`
	StartString string       `json:"startString"`
	Active      bool         `json:"active"`
	Boss        string       `json:"boss"`
	Faction     string       `json:"faction"`
	Missions    []outMission `json:"missions"`
	RewardPool  string       `json:"rewardPool"`
	Rewards     []string     `json:"rewards"`
}

func convertArchonHunt(raw *rawWorldState, t *tables) ([]byte, error) {
	if len(raw.LiteSorties) == 0 {
		return nil, fmt.Errorf("worldstate DE sans LiteSorties (pas de chasse aux archontes publiee)")
	}
	s := raw.LiteSorties[0]

	boss, factionName := s.Boss, ""
	if t.sortie != nil {
		if b, ok := t.sortie.Bosses[s.Boss]; ok {
			boss, factionName = b.Name, b.Faction
		}
	}

	missions := make([]outMission, 0, len(s.Missions))
	for _, m := range s.Missions {
		n := t.node(m.Node)
		missions = append(missions, outMission{
			Node:    n.Value,
			NodeKey: n.Value,
			Type:    t.missionType(m.MissionType, n),
			TypeKey: t.missionType(m.MissionType, n),
		})
	}

	activation, _ := s.Activation.Time()
	expiry, _ := s.Expiry.Time()
	now := time.Now()

	return marshal(outArchonHunt{
		ID:         s.ID.String(),
		Activation: s.Activation.iso(),
		Expiry:     s.Expiry.iso(),
		// warframestat a cesse de publier `active` — c'est ce qui a laisse le
		// bot archon muet pendant des mois. On le calcule ici, et le bot le
		// recalcule aussi de son cote : deux garde-fous valent mieux qu'un
		// booleen d'API.
		Active:     now.After(activation) && now.Before(expiry),
		Boss:       boss,
		Faction:    factionName,
		Missions:   missions,
		RewardPool: humanise(s.Reward),
		Rewards:    []string{},
	})
}

// --- Actualites (bot hotfix) ------------------------------------------------

type outNews struct {
	ID        string `json:"id"`
	Message   string `json:"message"`
	Link      string `json:"link"`
	ImageLink string `json:"imageLink"`
	Priority  bool   `json:"priority"`
	Date      string `json:"date"`
	Update    bool   `json:"update"`
}

func convertNews(raw *rawWorldState) ([]byte, error) {
	if len(raw.Events) == 0 {
		return nil, fmt.Errorf("worldstate DE sans Events")
	}

	out := make([]outNews, 0, len(raw.Events))
	for _, e := range raw.Events {
		message := ""
		for _, m := range e.Messages {
			if m.LanguageCode == "en" {
				message = m.Message
				break
			}
		}

		// Certains messages ne sont qu'une cle de localisation
		// (/Lotus/Language/...) que seule la table de langues de WFCD sait
		// resoudre. On les ecarte plutot que d'afficher un chemin interne.
		if message == "" || strings.HasPrefix(message, "/Lotus/") {
			continue
		}

		date := e.Date.iso()
		if date == "" {
			date = e.EventStartDate.iso()
		}

		out = append(out, outNews{
			ID:        e.ID.String(),
			Message:   strings.TrimSpace(message),
			Link:      e.Prop,
			ImageLink: e.Icon,
			Priority:  e.Priority,
			Date:      date,
			Update:    strings.Contains(strings.ToLower(message), "update"),
		})
	}

	if len(out) == 0 {
		return nil, fmt.Errorf("aucune actualite lisible dans le worldstate DE")
	}
	return marshal(out)
}

// --- Sortie du jour ---------------------------------------------------------

type outSortieVariant struct {
	MissionType         string `json:"missionType"`
	MissionTypeKey      string `json:"missionTypeKey"`
	Modifier            string `json:"modifier"`
	ModifierDescription string `json:"modifierDescription"`
	Node                string `json:"node"`
	NodeKey             string `json:"nodeKey"`
}

type outSortie struct {
	ID         string             `json:"id"`
	Activation string             `json:"activation"`
	Expiry     string             `json:"expiry"`
	Boss       string             `json:"boss"`
	Faction    string             `json:"faction"`
	FactionKey string             `json:"factionKey"`
	RewardPool string             `json:"rewardPool"`
	Variants   []outSortieVariant `json:"variants"`
}

func convertSortie(raw *rawWorldState, t *tables) ([]byte, error) {
	if len(raw.Sorties) == 0 {
		return nil, fmt.Errorf("worldstate DE sans Sorties")
	}
	s := raw.Sorties[0]

	boss, factionName := s.Boss, ""
	if t.sortie != nil {
		if b, ok := t.sortie.Bosses[s.Boss]; ok {
			boss, factionName = b.Name, b.Faction
		}
	}

	variants := make([]outSortieVariant, 0, len(s.Variants))
	for _, v := range s.Variants {
		n := t.node(v.Node)
		mt := t.missionType(v.MissionType, n)

		modifier, description := v.Modifier, ""
		if t.sortie != nil {
			if m, ok := t.sortie.ModifierTypes[v.Modifier]; ok {
				modifier = m
			}
			description = t.sortie.ModifierDescriptions[v.Modifier]
		}

		variants = append(variants, outSortieVariant{
			MissionType:         mt,
			MissionTypeKey:      mt,
			Modifier:            modifier,
			ModifierDescription: description,
			Node:                n.Value,
			NodeKey:             n.Value,
		})
	}

	return marshal(outSortie{
		ID:         s.ID.String(),
		Activation: s.Activation.iso(),
		Expiry:     s.Expiry.iso(),
		Boss:       boss,
		Faction:    factionName,
		FactionKey: factionName,
		RewardPool: humanise(s.Reward),
		Variants:   variants,
	})
}

// --- Baro Ki'Teer -----------------------------------------------------------

type outVoidTraderItem struct {
	Item       string  `json:"item"`
	Ducats     float64 `json:"ducats"`
	Credits    float64 `json:"credits"`
	UniqueName string  `json:"uniqueName"`
}

type outVoidTrader struct {
	ID         string              `json:"id"`
	Activation string              `json:"activation"`
	Expiry     string              `json:"expiry"`
	Character  string              `json:"character"`
	Location   string              `json:"location"`
	Active     bool                `json:"active"`
	Inventory  []outVoidTraderItem `json:"inventory"`
}

func convertVoidTrader(raw *rawWorldState, t *tables) ([]byte, error) {
	if len(raw.VoidTraders) == 0 {
		return nil, fmt.Errorf("worldstate DE sans VoidTraders")
	}
	v := raw.VoidTraders[0]

	// L'inventaire n'est publie qu'a l'arrivee de Baro — c'est vrai des deux
	// cotes, ce n'est pas une limite du repli.
	inventory := make([]outVoidTraderItem, 0, len(v.Manifest))
	for _, it := range v.Manifest {
		inventory = append(inventory, outVoidTraderItem{
			Item:       humanise(it.ItemType),
			Ducats:     float64(it.PrimePrice),
			Credits:    float64(it.RegularPrice),
			UniqueName: it.ItemType,
		})
	}

	activation, _ := v.Activation.Time()
	expiry, _ := v.Expiry.Time()
	now := time.Now()

	return marshal(outVoidTrader{
		ID:         v.ID.String(),
		Activation: v.Activation.iso(),
		Expiry:     v.Expiry.iso(),
		Character:  traderName(v.Character),
		Location:   t.node(v.Node).Value,
		Active:     now.After(activation) && now.Before(expiry),
		Inventory:  inventory,
	})
}

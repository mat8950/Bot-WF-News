package worldstate

// Structures brutes du worldstate de Digital Extremes.
//
// Le format est du BSON serialise en JSON : les dates arrivent en
// {"$date":{"$numberLong":"ms"}} et les identifiants en {"$oid":"..."}. C'est
// verbeux, mais c'est la source de verite du jeu.

import (
	"encoding/json"
	"fmt"
	"log"
	"strconv"
	"strings"
	"time"
)

// rawID reproduit la forme Mongo de l'identifiant.
//
// Point verifie dans WorldStateObject.ts du parseur WFCD avant d'ecrire une
// ligne de ce module : `this.id = data._id ? data._id.$oid || data._id.$id`.
// L'identifiant de warframestat EST celui de Digital Extremes, en passe-plat.
// Les fichiers de deduplication des bots restent donc valides des deux cotes :
// **basculer de source ne renotifie rien**. Sans cette propriete, chaque
// bascule reposterait tout le contenu en cours.
type rawID struct {
	Oid string `json:"$oid"`
	ID  string `json:"$id"`
}

func (i rawID) String() string {
	if i.Oid != "" {
		return i.Oid
	}
	return i.ID
}

type rawDate struct {
	Date struct {
		NumberLong string `json:"$numberLong"`
	} `json:"$date"`
}

func (d rawDate) Time() (time.Time, error) {
	raw := d.Date.NumberLong
	if raw == "" {
		return time.Time{}, fmt.Errorf("date absente")
	}
	ms, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		return time.Time{}, fmt.Errorf("date illisible %q: %w", raw, err)
	}
	return time.UnixMilli(ms).UTC(), nil
}

// iso rend la date au format que les bots savent relire (time.RFC3339 avec
// millisecondes, comme warframestat).
func (d rawDate) iso() string {
	t, err := d.Time()
	if err != nil {
		return ""
	}
	return t.Format(isoLayout)
}

const isoLayout = "2006-01-02T15:04:05.000Z"

type rawWorldState struct {
	Time int64 `json:"Time"`

	ActiveMissions []rawActiveMission `json:"ActiveMissions"`

	// VoidStorms porte les fissures Railjack (tempetes du Vide). Elles ont la
	// meme forme qu'une ActiveMission, sans MissionType ni Modifier : le palier
	// est dans ActiveMissionTier. Sans ce champ, convertFissures ne voyait
	// jamais de tempete et son IsStorm restait mort.
	VoidStorms []rawActiveMission `json:"VoidStorms"`

	Invasions   []rawInvasion   `json:"Invasions"`
	LiteSorties []rawLiteSortie `json:"LiteSorties"`
	Sorties     []rawSortie     `json:"Sorties"`
	Events      []rawEvent      `json:"Events"`
	VoidTraders []rawVoidTrader `json:"VoidTraders"`
}

type rawActiveMission struct {
	ID                rawID   `json:"_id"`
	Node              string  `json:"Node"`
	MissionType       string  `json:"MissionType"`
	Modifier          string  `json:"Modifier"`
	ActiveMissionTier string  `json:"ActiveMissionTier"`
	Hard              bool    `json:"Hard"`
	Activation        rawDate `json:"Activation"`
	Expiry            rawDate `json:"Expiry"`
}

type rawCountedItem struct {
	ItemType  string `json:"ItemType"`
	ItemCount int    `json:"ItemCount"`
}

type rawReward struct {
	CountedItems []rawCountedItem `json:"countedItems"`
	Items        []string         `json:"items"`
	Credits      int              `json:"credits"`
}

// UnmarshalJSON tolere les deux formes que Digital Extremes emploie pour une
// recompense.
//
// Une invasion sans recompense pour un camp arrive en tableau vide (`[]`) et non
// en objet vide (`{}`) — sequelle de la serialisation JavaScript en amont, ou un
// dictionnaire vide devient une liste. Constate sur la charge utile reelle du
// 2026-08-20 : **9 invasions sur 11** avaient `AttackerReward: []`. Un decodage
// strict rejetait donc le worldstate entier, ce qui aurait fait tomber le repli
// invasion au moment precis ou on en a besoin.
func (r *rawReward) UnmarshalJSON(data []byte) error {
	trimmed := strings.TrimSpace(string(data))
	if trimmed == "" || trimmed == "null" || strings.HasPrefix(trimmed, "[") {
		*r = rawReward{}
		return nil
	}

	// Alias pour ne pas rappeler cette methode recursivement.
	type plain rawReward
	var p plain
	if err := json.Unmarshal(data, &p); err != nil {
		return err
	}
	*r = rawReward(p)
	return nil
}

type rawInvasion struct {
	ID              rawID     `json:"_id"`
	Faction         string    `json:"Faction"`
	DefenderFaction string    `json:"DefenderFaction"`
	Node            string    `json:"Node"`
	Count           int       `json:"Count"`
	Goal            int       `json:"Goal"`
	LocTag          string    `json:"LocTag"`
	Completed       bool      `json:"Completed"`
	Activation      rawDate   `json:"Activation"`
	AttackerReward  rawReward `json:"AttackerReward"`
	DefenderReward  rawReward `json:"DefenderReward"`
}

type rawLiteSortieMission struct {
	MissionType string `json:"missionType"`
	Node        string `json:"node"`
}

type rawLiteSortie struct {
	ID         rawID                  `json:"_id"`
	Activation rawDate                `json:"Activation"`
	Expiry     rawDate                `json:"Expiry"`
	Reward     string                 `json:"Reward"`
	Boss       string                 `json:"Boss"`
	Missions   []rawLiteSortieMission `json:"Missions"`
}

type rawSortieVariant struct {
	MissionType string `json:"missionType"`
	Modifier    string `json:"modifierType"`
	Node        string `json:"node"`
}

type rawSortie struct {
	ID         rawID              `json:"_id"`
	Activation rawDate            `json:"Activation"`
	Expiry     rawDate            `json:"Expiry"`
	Boss       string             `json:"Boss"`
	Reward     string             `json:"Reward"`
	Variants   []rawSortieVariant `json:"Variants"`
}

type rawEventMessage struct {
	LanguageCode string `json:"LanguageCode"`
	Message      string `json:"Message"`
}

type rawEvent struct {
	ID             rawID             `json:"_id"`
	Messages       []rawEventMessage `json:"Messages"`
	Prop           string            `json:"Prop"`
	Icon           string            `json:"Icon"`
	Priority       bool              `json:"Priority"`
	Date           rawDate           `json:"Date"`
	EventStartDate rawDate           `json:"EventStartDate"`
}

type rawVoidTraderItem struct {
	ItemType     string `json:"ItemType"`
	PrimePrice   int    `json:"PrimePrice"`
	RegularPrice int    `json:"RegularPrice"`
}

type rawVoidTrader struct {
	ID         rawID               `json:"_id"`
	Activation rawDate             `json:"Activation"`
	Expiry     rawDate             `json:"Expiry"`
	Character  string              `json:"Character"`
	Node       string              `json:"Node"`
	Manifest   []rawVoidTraderItem `json:"Manifest"`
}

// marshal serialise une valeur deja mise a la forme de warframestat.
func marshal(v any) ([]byte, error) {
	data, err := json.Marshal(v)
	if err != nil {
		return nil, fmt.Errorf("serialisation: %w", err)
	}
	return data, nil
}

// logf centralise les avertissements du module. Les bots ecrivent tous sur le
// log standard, qui est capture par l'orchestrateur.
func logf(format string, args ...any) {
	log.Printf("⚠️  [worldstate] "+format, args...)
}

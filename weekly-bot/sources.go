package main

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Circuit et calendrier : la source officielle d'abord, warframestat en repli.
// L'ordre est inverse de celui des autres bots parce qu'elle seule donne les
// identifiants internes, donc les textes francais. Un worldstate fige est sans
// danger ici : une semaine n'est annoncee que si elle couvre l'instant present.
var (
	deWorldStateURL = "https://api.warframe.com/cdn/worldState.php"
	wfcdCircuitURL  = "https://api.warframestat.us/pc/duviriCycle"
	wfcdCalendarURL = "https://api.warframestat.us/pc/calendar"

	// Le stock d'Acrithis n'est publie par aucune API : les joueurs le relevent
	// chaque semaine sur cette page du wiki, avec la date du releve.
	acrithisURL = "https://wiki.warframe.com/w/Acrithis/Current_Offerings?action=raw"
)

// errNotReady : la source repond, mais pas encore pour la semaine en cours.
var errNotReady = errors.New("semaine en cours pas encore publiee")

type Circuit struct {
	Normal []string
	Hard   []string
	Expiry time.Time
}

type CalendarEvent struct {
	Kind  string // "challenge", "reward" ou "upgrade"
	Title string
	Desc  string
	Icon  string // recompenses seulement
}

type CalendarDay struct {
	Date   time.Time
	Events []CalendarEvent
}

type Calendar struct {
	Season string
	Expiry time.Time
	Days   []CalendarDay
}

type Offer struct {
	Quantity int
	Name     string
	Icon     string
	Price    int
	Loots    []string // cles de loot_roles, voir loot.go
}

type Acrithis struct {
	Observed time.Time
	Expiry   time.Time
	Offers   []Offer
}

// weekStart est le lundi 00:00 UTC de la semaine de t.
func weekStart(t time.Time) time.Time {
	t = t.UTC()
	day := time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
	return day.AddDate(0, 0, -(int(day.Weekday())+6)%7)
}

func (bot *WeeklyBot) get(ctx context.Context, url string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", userAgent)

	resp, err := bot.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s a renvoye %d", url, resp.StatusCode)
	}
	return io.ReadAll(io.LimitReader(resp.Body, 16<<20))
}

type deDate struct {
	Date struct {
		Ms string `json:"$numberLong"`
	} `json:"$date"`
}

func (d deDate) time() time.Time {
	ms, err := strconv.ParseInt(d.Date.Ms, 10, 64)
	if err != nil {
		return time.Time{}
	}
	return time.UnixMilli(ms).UTC()
}

type deWorldState struct {
	Circuit []struct {
		Activation deDate          `json:"Activation"`
		Expiry     deDate          `json:"Expiry"`
		Choices    []circuitChoice `json:"CategoryChoices"`
	} `json:"EndlessXpSchedule"`
	Calendar []struct {
		Activation deDate `json:"Activation"`
		Expiry     deDate `json:"Expiry"`
		Season     string `json:"Season"`
		Days       []struct {
			Day    int `json:"day"`
			Events []struct {
				Type      string `json:"type"`
				Challenge string `json:"challenge"`
				Upgrade   string `json:"upgrade"`
				Reward    string `json:"reward"`
			} `json:"events"`
		} `json:"Days"`
	} `json:"KnownCalendarSeasons"`
}

type circuitChoice struct {
	Category string   `json:"Category"`
	Choices  []string `json:"Choices"`
}

func (bot *WeeklyBot) fetchDE(ctx context.Context) (*deWorldState, error) {
	body, err := bot.get(ctx, deWorldStateURL)
	if err != nil {
		return nil, err
	}
	var ws deWorldState
	if err := json.Unmarshal(body, &ws); err != nil {
		return nil, fmt.Errorf("worldstate illisible: %w", err)
	}
	return &ws, nil
}

func covers(start, end, now time.Time) bool {
	return !start.IsZero() && !now.Before(start) && now.Before(end)
}

func newCircuit(choices []circuitChoice, expiry time.Time) (*Circuit, error) {
	c := &Circuit{Expiry: expiry}
	for _, choice := range choices {
		switch choice.Category {
		case "EXC_NORMAL":
			c.Normal = choice.Choices
		case "EXC_HARD":
			c.Hard = choice.Choices
		}
	}
	if len(c.Normal) == 0 || len(c.Hard) == 0 {
		return nil, errors.New("rotation du Circuit incomplete")
	}
	return c, nil
}

func (bot *WeeklyBot) fetchCircuit(ctx context.Context) (*Circuit, error) {
	now := bot.now()
	ws, err := bot.fetchDE(ctx)
	if err == nil {
		for _, week := range ws.Circuit {
			if covers(week.Activation.time(), week.Expiry.time(), now) {
				return newCircuit(week.Choices, week.Expiry.time())
			}
		}
		err = errNotReady
	}
	log.Printf("🔀 Circuit: source officielle inexploitable (%v), repli sur warframestat", err)

	// warframestat ne date pas la rotation : on n'y croit que si le cycle de
	// Duviri qui l'accompagne est lui-meme en cours et ouvert cette semaine.
	body, err := bot.get(ctx, wfcdCircuitURL)
	if err != nil {
		return nil, err
	}
	var cycle struct {
		Activation time.Time `json:"activation"`
		Expiry     time.Time `json:"expiry"`
		Choices    []struct {
			Category string   `json:"categoryKey"`
			Choices  []string `json:"choices"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(body, &cycle); err != nil {
		return nil, err
	}
	if !covers(cycle.Activation, cycle.Expiry, now) || cycle.Activation.Before(weekStart(now)) {
		return nil, errNotReady
	}
	var choices []circuitChoice
	for _, c := range cycle.Choices {
		choices = append(choices, circuitChoice{Category: c.Category, Choices: c.Choices})
	}
	return newCircuit(choices, weekStart(now).AddDate(0, 0, 7))
}

//go:embed calendar_fr.json
var calendarFRJSON []byte

type calendarText struct {
	EN    string `json:"en"`
	Title string `json:"title"`
	Desc  string `json:"desc"`
	Icon  string `json:"icon"`
}

// calendarFR associe un identifiant interne (en minuscules) a son texte
// francais. Defis et recompenses viennent du dictionnaire du jeu ; les effets
// des bonus, absents de ce dictionnaire, sont traduits a la main.
var calendarFR = func() map[string]calendarText {
	table := map[string]calendarText{}
	if err := json.Unmarshal(calendarFRJSON, &table); err != nil {
		panic(err)
	}
	return table
}()

// calendarByEN retrouve le francais depuis le texte anglais de warframestat.
var calendarByEN = func() map[string]calendarText {
	index := map[string]calendarText{}
	for _, text := range calendarFR {
		if text.EN != "" {
			index[strings.ToLower(text.EN)] = text
		}
	}
	return index
}()

var camelBoundary = regexp.MustCompile(`([a-z])([A-Z0-9])`)

// calendarLabel rend un identifiant ; inconnu, il reste lisible plutot que
// d'etre cache : un nouvel objet du jeu doit apparaitre.
func calendarLabel(kind, id string) CalendarEvent {
	if text, ok := calendarFR[strings.ToLower(id)]; ok {
		return CalendarEvent{Kind: kind, Title: text.Title, Desc: text.Desc, Icon: text.Icon}
	}
	log.Printf("⚠️ Calendrier: texte francais absent pour %s", id)
	name := id[strings.LastIndex(id, "/")+1:]
	name = strings.TrimSuffix(strings.TrimPrefix(name, "Calendar"), "StoreItem")
	return CalendarEvent{Kind: kind, Title: camelBoundary.ReplaceAllString(name, "$1 $2")}
}

var seasonsFR = map[string]string{
	"CST_WINTER": "Hiver", "CST_SPRING": "Printemps", "CST_SUMMER": "Été", "CST_FALL": "Automne",
	"winter": "Hiver", "spring": "Printemps", "summer": "Été", "fall": "Automne", "autumn": "Automne",
}

func seasonName(raw string) string {
	if name, ok := seasonsFR[raw]; ok {
		return name
	}
	return seasonsFR[strings.ToLower(raw)]
}

func (bot *WeeklyBot) fetchCalendar(ctx context.Context) (*Calendar, error) {
	now := bot.now()
	ws, err := bot.fetchDE(ctx)
	if err == nil {
		for _, season := range ws.Calendar {
			if !covers(season.Activation.time(), season.Expiry.time(), now) {
				continue
			}
			c := &Calendar{Season: seasonName(season.Season), Expiry: season.Expiry.time()}
			for _, d := range season.Days {
				day := CalendarDay{Date: time.Date(1999, 1, d.Day, 0, 0, 0, 0, time.UTC)}
				for _, e := range d.Events {
					switch {
					case e.Challenge != "":
						day.Events = append(day.Events, calendarLabel("challenge", e.Challenge))
					case e.Upgrade != "":
						day.Events = append(day.Events, calendarLabel("upgrade", e.Upgrade))
					case e.Reward != "":
						day.Events = append(day.Events, calendarLabel("reward", e.Reward))
					}
				}
				if len(day.Events) > 0 {
					c.Days = append(c.Days, day)
				}
			}
			if len(c.Days) == 0 {
				return nil, errors.New("calendrier sans aucun evenement")
			}
			return c, nil
		}
		err = errNotReady
	}
	log.Printf("🔀 Calendrier: source officielle inexploitable (%v), repli sur warframestat", err)
	return bot.fetchCalendarWFCD(ctx, now)
}

func (bot *WeeklyBot) fetchCalendarWFCD(ctx context.Context, now time.Time) (*Calendar, error) {
	body, err := bot.get(ctx, wfcdCalendarURL)
	if err != nil {
		return nil, err
	}
	type text struct {
		Title       string `json:"title"`
		Description string `json:"description"`
	}
	var raw struct {
		Activation time.Time `json:"activation"`
		Expiry     time.Time `json:"expiry"`
		Season     string    `json:"season"`
		Days       []struct {
			Date   time.Time `json:"date"`
			Events []struct {
				Challenge  *text  `json:"challenge"`
				Upgrade    *text  `json:"upgrade"`
				Reward     string `json:"reward"`
				UniqueName string `json:"uniqueName"`
			} `json:"events"`
		} `json:"days"`
	}
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil, err
	}
	if !covers(raw.Activation, raw.Expiry, now) {
		return nil, errNotReady
	}

	c := &Calendar{Season: seasonName(raw.Season), Expiry: raw.Expiry}
	for _, d := range raw.Days {
		day := CalendarDay{Date: d.Date}
		for _, e := range d.Events {
			switch {
			case e.Challenge != nil:
				ev := CalendarEvent{Kind: "challenge", Title: e.Challenge.Title, Desc: e.Challenge.Description}
				if fr, ok := calendarByEN[strings.ToLower(e.Challenge.Description)]; ok {
					ev.Title, ev.Desc = fr.Title, fr.Desc
				}
				day.Events = append(day.Events, ev)
			case e.Upgrade != nil:
				ev := CalendarEvent{Kind: "upgrade", Title: e.Upgrade.Title, Desc: e.Upgrade.Description}
				if fr, ok := calendarByEN[strings.ToLower(e.Upgrade.Title)]; ok {
					ev.Title, ev.Desc = fr.Title, fr.Desc
				}
				day.Events = append(day.Events, ev)
			case e.UniqueName != "":
				day.Events = append(day.Events, calendarLabel("reward", e.UniqueName))
			case e.Reward != "":
				day.Events = append(day.Events, CalendarEvent{Kind: "reward", Title: e.Reward})
			}
		}
		if len(day.Events) > 0 {
			c.Days = append(c.Days, day)
		}
	}
	if len(c.Days) == 0 {
		return nil, errors.New("calendrier sans aucun evenement")
	}
	return c, nil
}

// acrithisPool est la rotation hebdomadaire complete, prix en Pinces de Pathos
// (page Acrithis du wiki, relevee le 2026-12-24). Elle sert aussi de liste
// blanche : la page est modifiable par n'importe qui, donc rien de ce qu'elle
// contient n'est recopie tel quel sur Discord.
var acrithisPool = map[string]Offer{
	"orokin reactor":             {Quantity: 1, Name: "Schéma de Réacteur Orokin", Icon: "i_reactor", Price: 20},
	"orokin catalyst":            {Quantity: 1, Name: "Schéma de Catalyseur Orokin", Icon: "i_catalyst", Price: 20},
	"exilus warframe adapter":    {Quantity: 1, Name: "Adaptateur Exilus pour Warframe", Icon: "i_exiluswarframe", Price: 20},
	"exilus weapon adapter":      {Quantity: 1, Name: "Adaptateur Exilus pour Arme", Icon: "i_exilusweapon", Price: 20},
	"primary arcane adapter":     {Quantity: 1, Name: "Adaptateur d'Arcane (arme principale)", Icon: "i_arcaneprimary", Price: 25},
	"secondary arcane adapter":   {Quantity: 1, Name: "Adaptateur d'Arcane (arme secondaire)", Icon: "i_arcanesecondary", Price: 25},
	"forma":                      {Quantity: 1, Name: "Schéma de Forma", Icon: "i_forma", Price: 10},
	"melee riven mod":            {Quantity: 1, Name: "Mod Riven de Mêlée", Icon: "i_riven", Price: 15},
	"pistol riven mod":           {Quantity: 1, Name: "Mod Riven de Pistolet", Icon: "i_riven", Price: 15},
	"rifle riven mod":            {Quantity: 1, Name: "Mod Riven de Fusil", Icon: "i_riven", Price: 15},
	"kitgun riven mod":           {Quantity: 1, Name: "Mod Riven de Kitgun", Icon: "i_riven", Price: 15},
	"zaw riven mod":              {Quantity: 1, Name: "Mod Riven de Zaw", Icon: "i_riven", Price: 15},
	"shotgun riven mod":          {Quantity: 1, Name: "Mod Riven de Fusil à Pompe", Icon: "i_riven", Price: 15},
	"companion weapon riven mod": {Quantity: 1, Name: "Mod Riven d'Arme de Compagnon", Icon: "i_riven", Price: 20},
	"10,000 kuva":                {Quantity: 10000, Name: "Kuva", Icon: "i_kuva", Price: 10},
}

const acrithisOffers = 5

var (
	acrithisObservedRe = regexp.MustCompile(`#vardefine:AcrithisObserved\|([^}|]*)\}`)
	acrithisItemRe     = regexp.MustCompile(`#vardefine:AcrithisItem([1-5])\|([^}|]*)\}`)
)

func parseAcrithis(page string, now time.Time) (*Acrithis, error) {
	m := acrithisObservedRe.FindStringSubmatch(page)
	if m == nil {
		return nil, errors.New("date du releve introuvable")
	}
	observed, err := time.Parse("January 2, 2006", strings.TrimSpace(m[1]))
	if err != nil {
		return nil, fmt.Errorf("date du releve illisible: %q", m[1])
	}
	start := weekStart(now)
	if observed.Before(start) {
		return nil, errNotReady
	}
	if observed.After(now) {
		return nil, fmt.Errorf("releve date dans le futur (%s)", observed.Format("2006-01-02"))
	}

	a := &Acrithis{Observed: observed, Expiry: start.AddDate(0, 0, 7)}
	seen := map[string]bool{}
	for _, item := range acrithisItemRe.FindAllStringSubmatch(page, -1) {
		key := strings.ToLower(strings.TrimSpace(item[2]))
		offer, ok := acrithisPool[key]
		if !ok {
			return nil, fmt.Errorf("objet inconnu sur le wiki: %q", item[2])
		}
		if seen[key] {
			return nil, fmt.Errorf("objet en double sur le wiki: %q", item[2])
		}
		seen[key] = true
		offer.Loots = acrithisLoots(key, offer)
		a.Offers = append(a.Offers, offer)
	}
	if len(a.Offers) != acrithisOffers {
		return nil, fmt.Errorf("%d objets releves, %d attendus", len(a.Offers), acrithisOffers)
	}
	return a, nil
}

func (bot *WeeklyBot) fetchAcrithis(ctx context.Context) (*Acrithis, error) {
	body, err := bot.get(ctx, acrithisURL)
	if err != nil {
		return nil, err
	}
	return parseAcrithis(string(body), bot.now())
}

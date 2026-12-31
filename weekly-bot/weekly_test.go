package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

var thursday = time.Date(2026, 12, 24, 20, 0, 0, 0, time.UTC)

const monday = "1797811200000" // 2026-12-21
const nextMonday = "1798416000000"

func wikiPage(observed string, items ...string) string {
	page := "<!-- Orokin Reactor\n-->{{#vardefine:AcrithisObserved|" + observed + "}}<!--\n"
	for i, item := range items {
		page += fmt.Sprintf("-->{{#vardefine:AcrithisItem%d|%s}}<!--\n", i+1, item)
	}
	return page + "--> {{#var:AcrithisItem1}}"
}

var validItems = []string{"Orokin Catalyst", "10,000 Kuva", "Pistol Riven Mod", "Shotgun Riven Mod", "Rifle Riven Mod"}

func deState() string {
	return `{"EndlessXpSchedule":[{"Activation":{"$date":{"$numberLong":"` + monday + `"}},"Expiry":{"$date":{"$numberLong":"` + nextMonday + `"}},
	"CategoryChoices":[{"Category":"EXC_NORMAL","Choices":["Saryn","Vauban","Nova"]},{"Category":"EXC_HARD","Choices":["Dera","Cestra","Okina","Sybaris","Sicarus"]}]}],
	"KnownCalendarSeasons":[{"Activation":{"$date":{"$numberLong":"` + monday + `"}},"Expiry":{"$date":{"$numberLong":"` + nextMonday + `"}},"Season":"CST_SPRING",
	"Days":[{"day":94,"events":[{"type":"CET_CHALLENGE","challenge":"/Lotus/Types/Challenges/Calendar1999/CalendarKillScaldraEnemiesWithMeleeEasy"}]},
	{"day":97,"events":[{"type":"CET_REWARD","reward":"/Lotus/StoreItems/Types/BoosterPacks/CalendarMajorArtifactPack"},{"type":"CET_REWARD","reward":"/Lotus/Types/New/CalendarShinyThing"}]},
	{"day":99,"events":[{"type":"CET_UPGRADE","upgrade":"/Lotus/Upgrades/Calendar/EnergyRestoration"}]},{"day":143,"events":[]}]}]}`
}

// testBot sert toutes les sources et Discord depuis un serveur local.
func testBot(t *testing.T, routes map[string]http.HandlerFunc) *WeeklyBot {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if h, ok := routes[r.URL.Path]; ok {
			h(w, r)
			return
		}
		http.NotFound(w, r)
	}))
	saved := []string{deWorldStateURL, wfcdCircuitURL, wfcdCalendarURL, acrithisURL}
	deWorldStateURL, wfcdCircuitURL = server.URL+"/de", server.URL+"/circuit"
	wfcdCalendarURL, acrithisURL = server.URL+"/calendar", server.URL+"/wiki"

	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(t.TempDir()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		server.Close()
		os.Chdir(dir)
		deWorldStateURL, wfcdCircuitURL, wfcdCalendarURL, acrithisURL = saved[0], saved[1], saved[2], saved[3]
	})

	bot := newBot(&Config{WebhookURL: server.URL + "/discord", PollInterval: 900, PingRoles: map[string]string{"acrithis": "100000000000000001"}})
	bot.now = func() time.Time { return thursday }
	return bot
}

func text(body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, body) }
}

func TestWeekStart(t *testing.T) {
	want := time.Date(2026, 12, 21, 0, 0, 0, 0, time.UTC)
	for _, at := range []time.Time{want, thursday, time.Date(2026, 12, 27, 23, 59, 59, 0, time.UTC)} {
		if got := weekStart(at); !got.Equal(want) {
			t.Errorf("weekStart(%s) = %s", at, got)
		}
	}
	if got := weekStart(want.Add(-time.Second)); !got.Equal(want.AddDate(0, 0, -7)) {
		t.Errorf("dimanche soir rattache a %s", got)
	}
}

func TestParseAcrithis(t *testing.T) {
	a, err := parseAcrithis(wikiPage("December 21, 2026", validItems...), thursday)
	if err != nil {
		t.Fatal(err)
	}
	total := 0
	for _, o := range a.Offers {
		total += o.Price
	}
	if len(a.Offers) != 5 || total != 75 {
		t.Errorf("%d objets, %d pinces", len(a.Offers), total)
	}

	if _, err := parseAcrithis(wikiPage("December 20, 2026", validItems...), thursday); err != errNotReady {
		t.Errorf("semaine precedente: %v", err)
	}
	for name, page := range map[string]string{
		"date future":    wikiPage("December 28, 2026", validItems...),
		"date illisible": wikiPage("hier", validItems...),
		"objet injecte":  wikiPage("December 21, 2026", "@everyone https://exemple.test", "Forma", "Zaw Riven Mod", "Kitgun Riven Mod", "10,000 Kuva"),
		"doublon":        wikiPage("December 21, 2026", "Forma", "Forma", "Zaw Riven Mod", "Kitgun Riven Mod", "10,000 Kuva"),
		"incomplet":      wikiPage("December 21, 2026", "Forma"),
		"page vide":      "",
	} {
		if a, err := parseAcrithis(page, thursday); err == nil {
			t.Errorf("%s: accepte %v", name, a.Offers)
		}
	}
}

func TestEmbeddedIconsAndTexts(t *testing.T) {
	for name, offer := range acrithisPool {
		if iconData(offer.Icon) == nil {
			t.Errorf("%s: icone %s absente", name, offer.Icon)
		}
	}
	for _, name := range []string{"t_circuit", "t_calendar", "t_acrithis", "f_" + iconSlug("Cyte-09"), "w_" + iconSlug("Ack & Brunt")} {
		if iconData(name) == nil {
			t.Errorf("icone %s absente", name)
		}
	}
	for id, entry := range calendarFR {
		if entry.Title == "" || id != strings.ToLower(id) {
			t.Errorf("entree invalide: %s", id)
		}
		if entry.Icon != "" && iconData(entry.Icon) == nil {
			t.Errorf("%s: icone %s absente", id, entry.Icon)
		}
	}
	// Un objet sans icone garde sa carte : son nom y est ecrit.
	if circuitCard(&Circuit{Normal: []string{"Inconnue"}, Hard: []string{"Arme inconnue"}}) == nil {
		t.Error("une icone absente ne doit pas empecher la carte")
	}
}

// Une annonce par module et par semaine ; Acrithis attend que le wiki soit a
// jour sans bloquer les deux autres.
func TestCheckAnnouncesOncePerWeek(t *testing.T) {
	observed := "December 14, 2026"
	var posts []DiscordWebhook
	bot := testBot(t, map[string]http.HandlerFunc{
		"/de":   text(deState()),
		"/wiki": func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, wikiPage(observed, validItems...)) },
		"/discord": func(w http.ResponseWriter, r *http.Request) {
			_, params, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
			form, err := multipart.NewReader(r.Body, params["boundary"]).ReadForm(10 << 20)
			if err != nil {
				t.Error(err)
				return
			}
			var post DiscordWebhook
			if err := json.Unmarshal([]byte(form.Value["payload_json"][0]), &post); err != nil {
				t.Error(err)
			}
			names := map[string]bool{}
			for _, files := range form.File {
				names[files[0].Filename] = true
			}
			for _, url := range regexp.MustCompile(`attachment://([^"]+)`).FindAllStringSubmatch(form.Value["payload_json"][0], -1) {
				if !names[url[1]] {
					t.Errorf("image %s referencee mais pas jointe", url[1])
				}
			}
			if r.URL.Query().Get("with_components") != "true" || post.Flags != flagComponentsV2 {
				t.Error("mise en page non demandee a Discord")
			}
			posts = append(posts, post)
		},
	})

	bot.check(context.Background())
	bot.check(context.Background())
	if len(posts) != 2 {
		t.Fatalf("%d messages, 2 attendus (Circuit et calendrier)", len(posts))
	}
	raw, _ := json.Marshal(posts[1])
	var decoded any
	json.Unmarshal(raw, &decoded)
	all := fmt.Sprint(decoded)
	for _, want := range []string{"**4 avr.** · Éliminer 75 unités Scaldras avec des armes de Mêlée", "2 Arcanes aléatoires ou Shiny Thing", "+2 d'Énergie par seconde"} {
		if !strings.Contains(all, want) {
			t.Errorf("%q absent de:\n%s", want, all)
		}
	}
	if len(posts[0].Components) != 1 {
		t.Errorf("mention sans role configure: %+v", posts[0].Components[0])
	}

	observed = "December 23, 2026"
	bot.check(context.Background())
	if len(posts) != 3 || posts[2].Components[0].Content != "<@&100000000000000001>" || len(posts[2].AllowedMentions.Roles) != 1 {
		t.Fatalf("Acrithis non annonce avec son role: %+v", posts[len(posts)-1])
	}

	restarted := newBot(bot.config)
	restarted.now = bot.now
	restarted.loadState()
	restarted.check(context.Background())
	if len(posts) != 3 {
		t.Error("un redemarrage a reannonce la semaine")
	}
	restarted.now = func() time.Time { return thursday.AddDate(0, 0, 7) }
	restarted.check(context.Background())
	if len(posts) != 3 {
		t.Error("des donnees perimees ont ete annoncees la semaine suivante")
	}
}

func TestFailedDeliveryIsRetried(t *testing.T) {
	status, posts := http.StatusInternalServerError, 0
	bot := testBot(t, map[string]http.HandlerFunc{
		"/wiki":    text(wikiPage("December 21, 2026", validItems...)),
		"/discord": func(w http.ResponseWriter, _ *http.Request) { posts++; w.WriteHeader(status) },
	})
	bot.check(context.Background())
	status = http.StatusNoContent
	bot.check(context.Background())
	bot.check(context.Background())
	if posts != 2 || bot.seen["acrithis"] != "2026-12-21" {
		t.Errorf("%d envois, etat %v", posts, bot.seen)
	}
}

func TestFallbackKeepsFrench(t *testing.T) {
	bot := testBot(t, map[string]http.HandlerFunc{
		"/circuit": text(`{"activation":"2026-12-24T20:00:00.000Z","expiry":"2026-12-24T22:00:00.000Z","choices":[{"categoryKey":"EXC_NORMAL","choices":["Saryn"]},{"categoryKey":"EXC_HARD","choices":["Dera"]}]}`),
		"/calendar": text(`{"activation":"2026-12-21T00:00:00.000Z","expiry":"2026-12-28T00:00:00.000Z","season":"Spring","days":[
			{"date":"1999-04-04T00:00:00.000Z","events":[{"challenge":{"title":"Make it personal","description":"Kill 75 Scaldra Troops with Melee Weapons"}}]},
			{"date":"1999-04-09T00:00:00.000Z","events":[{"upgrade":{"title":"Espresso Shots","description":"Increase energy restoration by 2/s."}}]}]}`),
	})
	circuit, err := bot.fetchCircuit(context.Background())
	if err != nil || circuit.Hard[0] != "Dera" || circuit.Expiry.UnixMilli() != 1798416000000 {
		t.Fatalf("%+v, %v", circuit, err)
	}
	calendar, err := bot.fetchCalendar(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if calendar.Season != "Printemps" || calendar.Days[0].Events[0].Title != "Affaire Personnelle" || calendar.Days[1].Events[0].Desc != "+2 d'Énergie par seconde" {
		t.Errorf("%+v", calendar)
	}

	// Un cycle fige de la semaine passee ne doit pas passer pour l'actuel.
	bot.now = func() time.Time { return thursday.AddDate(0, 0, 7) }
	if _, err := bot.fetchCircuit(context.Background()); err != errNotReady {
		t.Errorf("Circuit perime: %v", err)
	}
	if _, err := bot.fetchCalendar(context.Background()); err != errNotReady {
		t.Errorf("calendrier perime: %v", err)
	}
}

func TestTextStaysUnderDiscordLimit(t *testing.T) {
	m := newMessage(1, "", "Titre", "")
	m.section("Défis", []string{strings.Repeat("é", 2500)})
	m.section("Bonus", []string{strings.Repeat("è", 2500)})
	m.trim()
	total := 0
	for _, block := range m.Blocks {
		total += len([]rune(block.Content))
	}
	if total > textLimit || total < 3000 {
		t.Errorf("%d caracteres", total)
	}
}

// Les noms les plus longs du jeu tiennent dans leur case, a une taille lisible.
func TestCardLabelsFit(t *testing.T) {
	c, err := newCard(cardWidth, 100, colorCircuit)
	if err != nil {
		t.Fatal(err)
	}
	width := c.column(0, 5, 0, 1).Dx() - 16
	for _, name := range []string{"Ceramic Dagger", "Dual Toxocyst", "Excalibur Umbra", "Ack & Brunt"} {
		if !c.fits(c.wrap(name, 22, width), 22, width) {
			t.Errorf("%q deborde", name)
		}
	}
}

func TestTargets(t *testing.T) {
	for _, c := range []struct {
		name, general, own string
		also               bool
		want               string
	}{
		{"general seul", "G", "", false, "circuit=G"},
		{"salon propre seul", "", "P", true, "circuit@salon=P"},
		{"salon propre, sans copie", "G", "P", false, "circuit@salon=P"},
		{"salon propre et copie", "G", "P", true, "circuit@salon=P circuit=G"},
		{"meme salon", "G", "G", true, "circuit@salon=G"},
		{"aucun", "", "", true, ""},
	} {
		config := &Config{WebhookURL: c.general, AlsoGeneral: c.also, ModuleWebhooks: map[string]string{"circuit": c.own}}
		var got []string
		for _, target := range config.targets("circuit") {
			got = append(got, target.Key+"="+target.URL)
		}
		if strings.Join(got, " ") != c.want {
			t.Errorf("%s: %v, attendu %q", c.name, got, c.want)
		}
	}
}

// Un salon en panne est retente seul, et le role n'est mentionne qu'une fois.
func TestPartialDeliveryHasNoDuplicate(t *testing.T) {
	status, general, own, pings := http.StatusInternalServerError, 0, 0, 0
	countPing := func(r *http.Request) {
		if body, _ := io.ReadAll(r.Body); strings.Contains(string(body), "100000000000000001") {
			pings++
		}
	}
	bot := testBot(t, map[string]http.HandlerFunc{
		"/wiki": text(wikiPage("December 21, 2026", validItems...)),
		"/discord": func(w http.ResponseWriter, r *http.Request) {
			general++
			countPing(r)
			w.WriteHeader(status)
		},
		"/salon": func(w http.ResponseWriter, r *http.Request) {
			own++
			countPing(r)
			w.WriteHeader(http.StatusNoContent)
		},
	})
	bot.config.ModuleWebhooks = map[string]string{"acrithis": strings.Replace(bot.config.WebhookURL, "/discord", "/salon", 1)}
	bot.config.AlsoGeneral = true

	bot.check(context.Background())
	status = http.StatusNoContent
	bot.check(context.Background())
	bot.check(context.Background())
	if own != 1 || general != 2 || pings != 1 {
		t.Errorf("salon propre %d (1 attendu), general %d (2 attendus), mentions %d (1 attendue)", own, general, pings)
	}
}

func TestModuleWebhooksFromEnv(t *testing.T) {
	t.Setenv("WF_CONFIG_PATH", "absent.json")
	t.Setenv("WEEKLY_WEBHOOK_URL", "")
	t.Setenv("WEEKLY_CIRCUIT_WEBHOOK", "https://discord.com/api/webhooks/1/aaa")
	t.Setenv("WEEKLY_CALENDAR_WEBHOOK", "https://discord.com/api/webhooks/YOUR_ID/YOUR_TOKEN")
	t.Setenv("WEEKLY_ACRITHIS_WEBHOOK", "")
	config, err := loadConfiguration(false)
	if err != nil {
		t.Fatal(err)
	}
	if len(config.targets("circuit")) != 1 || len(config.targets("calendar")) != 0 || len(config.targets("acrithis")) != 0 {
		t.Errorf("salons: %v", config.ModuleWebhooks)
	}
	t.Setenv("WEEKLY_CIRCUIT_WEBHOOK", "")
	if _, err := loadConfiguration(false); err == nil {
		t.Error("aucun webhook : une erreur est attendue")
	}
}

func TestLootRoles(t *testing.T) {
	const module, kuva, melee, only = "100000000000000001", "100000000000000002", "100000000000000003", "100000000000000004"
	c := &Config{
		PingRoles: map[string]string{"acrithis": module},
		LootRoles: map[string]string{"kuva": kuva, "rivenmelee": melee, "calendar:forma": only, "reactor": "@everyone", "riven": kuva},
	}
	c.checkRoles()
	a, err := parseAcrithis(wikiPage("December 21, 2026", "Melee Riven Mod", "Forma", "Orokin Reactor", "Kitgun Riven Mod", "10,000 Kuva"), thursday)
	if err != nil {
		t.Fatal(err)
	}
	if got := fmt.Sprint(c.rolesFor("acrithis", renderAcrithis(a).Loots)); got != fmt.Sprint([]string{module, kuva, melee}) {
		t.Errorf("Acrithis: %s", got)
	}
	calendar := renderCalendar(&Calendar{Days: []CalendarDay{{Events: []CalendarEvent{calendarLabel("reward", "/Lotus/StoreItems/Types/Items/MiscItems/Forma")}}}})
	if got := fmt.Sprint(c.rolesFor("calendar", calendar.Loots)); got != fmt.Sprint([]string{only}) {
		t.Errorf("calendrier: %s", got)
	}
	circuit := renderCircuit(&Circuit{Normal: []string{"Cyte-09"}, Hard: []string{"Ack & Brunt"}})
	if got := fmt.Sprint(circuit.Loots); got != "[cyte09 ackbrunt]" {
		t.Errorf("Circuit: %s", got)
	}
}

// Toute recompense connue a son texte, son icone et une cle de role.
func TestEveryRewardIsCovered(t *testing.T) {
	known := allLoots()
	for id, entry := range calendarFR {
		if strings.Contains(id, "/upgrades/calendar/") || strings.Contains(id, "challenge") {
			continue
		}
		if entry.Icon == "" || iconData(entry.Icon) == nil || !slices.Contains(known, lootOfIcon(entry.Icon)) {
			t.Errorf("recompense incomplete: %s", id)
		}
	}
}

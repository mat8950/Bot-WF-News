package main

import (
	"bytes"
	"image/png"
	"strings"
	"testing"
	"time"
)

func TestCalendarWeek(t *testing.T) {
	bot := newTestBot(t)
	// Le dimanche 28 mars 2027 passe a l'heure d'ete : 23 heures.
	monday := time.Date(2027, 3, 22, 0, 0, 0, 0, planningZone)
	bot.schedule = nil
	for ts := monday.Unix() - 3600; ts <= monday.AddDate(0, 0, 7).Unix(); ts += 3600 {
		bot.schedule = append(bot.schedule, ScheduleEntry{ts, "SolNode2"}) // Cinxia, S
	}
	for i, missions := range bot.calendarWeek(monday) {
		want := 24
		if i == 6 {
			want = 23
		}
		if len(missions) != want {
			t.Errorf("jour %d: %d missions, %d attendues", i, len(missions), want)
		}
	}
	if m := bot.calendarWeek(monday)[0][0]; m.Hour != 0 || m.Node != "Cinxia" || m.Tier != "S" {
		t.Errorf("premiere mission: %+v", m)
	}

	var out bytes.Buffer
	if err := bot.renderCalendar(&out, monday); err != nil {
		t.Fatal(err)
	}
	if _, err := png.Decode(&out); err != nil {
		t.Fatal(err)
	}
}

func TestWeekLabel(t *testing.T) {
	for day, want := range map[string]string{
		"2026-12-27": "21 au 27 décembre 2026", // dimanche : encore la semaine en cours
		"2026-12-28": "28 décembre 2026 au 3 janvier 2027",
		"2027-02-01": "1 au 7 février 2027",
		"2027-03-31": "29 mars au 4 avril 2027",
	} {
		d, _ := time.ParseInLocation("2006-01-02", day, planningZone)
		if got := weekLabel(weekOf(d)); got != want {
			t.Errorf("%s: %q, %q attendu", day, got, want)
		}
	}
}

func TestCalendarPublieEtRenouvele(t *testing.T) {
	status := 0
	bot, calls := planningTestBot(t, &status)
	first := time.Date(2027, 1, 31, 22, 0, 0, 0, planningZone) // dimanche soir
	bot.schedule = nil
	for i := int64(0); i < 24*30; i++ {
		bot.schedule = append(bot.schedule, ScheduleEntry{first.Unix() + i*3600, "SolNode2"})
	}

	check := func(step string, slot, total int, method, path string) {
		t.Helper()
		bot.now = func() time.Time { return bot.slotStart(slot) }
		bot.updateCalendar()
		if len(*calls) != total {
			t.Fatalf("%s: %d appels, %d attendus", step, len(*calls), total)
		}
		if last := (*calls)[total-1]; last.method != method || !strings.HasSuffix(last.path, path) {
			t.Fatalf("%s: %s %s", step, last.method, last.path)
		}
	}

	check("publication", 0, 1, "POST", "/jeton")
	body := (*calls)[0].body
	if strings.Count(body, `filename="arbitrages-semaine-`) != 3 || !strings.Contains(body, "2027-01-25.png") || !strings.Contains(body, `"allowed_mentions":{"parse":[]}`) {
		t.Error("contenu inattendu")
	}
	check("dimanche 23 h, rien a changer", 1, 1, "POST", "/jeton")

	// Minuit : le nouveau message, puis la suppression de l'ancien.
	check("nouvelle semaine", 2, 3, "DELETE", "/messages/msg1")
	if post := (*calls)[1]; post.method != "POST" || strings.Contains(post.body, "2027-01-25.png") || !strings.Contains(post.body, "2027-02-15.png") {
		t.Error("republication attendue avant la suppression")
	}

	// Un changement de tier modifie le message en place.
	bot.tierByNode = map[string]string{}
	check("tiers modifies", 3, 4, "PATCH", "/messages/msg2")
}

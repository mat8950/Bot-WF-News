package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"io"
	"log"
	"mime/multipart"
	"os"
	"strings"
	"time"

	"golang.org/x/image/font"
	"golang.org/x/image/font/gofont/gobold"
	"golang.org/x/image/font/gofont/goregular"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/math/fixed"
)

// Calendrier hebdomadaire en image : une colonne par jour, toutes les missions a
// ping avec leur heure francaise, dans la couleur de leur tier. Tout vient du
// planning et de "tiers" : changer la config suffit a changer l'image.
const (
	calendarStateFile = "calendar_state.json"
	calendarWeeks     = 3

	calMargin  = 32
	calCellW   = 252
	calGap     = 8
	calHeader  = 150
	calLine    = 32
	calMinRows = 4
)

var (
	calBackground = color.RGBA{0x1e, 0x1f, 0x22, 0xff}
	calCell       = color.RGBA{0x2b, 0x2d, 0x31, 0xff}
	calWeekend    = color.RGBA{0x32, 0x34, 0x3a, 0xff}
	calText       = color.RGBA{0xf2, 0xf3, 0xf5, 0xff}
	calMuted      = color.RGBA{0xa0, 0xa4, 0xac, 0xff}

	calDays   = []string{"Lundi", "Mardi", "Mercredi", "Jeudi", "Vendredi", "Samedi", "Dimanche"}
	calMonths = []string{"janvier", "février", "mars", "avril", "mai", "juin", "juillet",
		"août", "septembre", "octobre", "novembre", "décembre"}
)

func tierColor(tier string) color.RGBA {
	switch tier {
	case "S":
		return color.RGBA{0xf5, 0xc5, 0x42, 0xff}
	case "A":
		return color.RGBA{0xf0, 0x8c, 0x3a, 0xff}
	default:
		return color.RGBA{0xb0, 0x7c, 0xf0, 0xff}
	}
}

type calendarMission struct {
	Hour       int
	Node, Tier string
}

// weekOf renvoie le lundi 00:00, heure francaise, de la semaine de t.
func weekOf(t time.Time) time.Time {
	t = t.In(planningZone)
	return time.Date(t.Year(), t.Month(), t.Day()-(int(t.Weekday())+6)%7, 0, 0, 0, 0, planningZone)
}

func weekLabel(monday time.Time) string {
	sunday := monday.AddDate(0, 0, 6)
	from := fmt.Sprint(monday.Day())
	if monday.Month() != sunday.Month() {
		from += " " + calMonths[monday.Month()-1]
	}
	if monday.Year() != sunday.Year() {
		from += fmt.Sprintf(" %d", monday.Year())
	}
	return fmt.Sprintf("%s au %d %s %d", from, sunday.Day(), calMonths[sunday.Month()-1], sunday.Year())
}

// calendarWeek range les missions a ping de la semaine par jour francais.
func (bot *ArbitrationBot) calendarWeek(monday time.Time) [7][]calendarMission {
	var days [7][]calendarMission
	next := monday.AddDate(0, 0, 7)
	for i := max(bot.indexAt(monday.Unix()), 0); i < len(bot.schedule) && bot.schedule[i].Start < next.Unix(); i++ {
		if bot.schedule[i].Start < monday.Unix() {
			continue
		}
		a := bot.arbitrationAt(i)
		tier := bot.tierOf(a)
		if !bot.isPingTier(tier) {
			continue
		}
		start := a.Start.In(planningZone)
		day := (int(start.Weekday()) + 6) % 7
		days[day] = append(days[day], calendarMission{start.Hour(), a.Node, tier})
	}
	return days
}

// updateCalendar garde un seul message avec la semaine en cours et les deux
// suivantes, dans le salon du planning. Il est republie chaque dimanche a
// minuit passe (lundi 00:00, heure francaise) et modifie quand les tiers ou le planning changent.
func (bot *ArbitrationBot) updateCalendar() {
	if bot.config.PlanningWebhookURL == "" {
		return
	}
	idx := bot.indexAt(bot.now().Unix())
	if idx < 0 || bot.schedule[idx].Start == bot.calendarSlot {
		return
	}
	slot := bot.schedule[idx].Start

	monday := weekOf(time.Unix(slot, 0))
	weeks := make([]time.Time, calendarWeeks)
	content := make([][7][]calendarMission, calendarWeeks)
	for i := range weeks {
		weeks[i] = monday.AddDate(0, 0, 7*i)
		content[i] = bot.calendarWeek(weeks[i])
	}
	raw, err := json.Marshal(content)
	if err != nil {
		log.Printf("⚠️ Calendrier non genere: %v", err)
		return
	}
	sum := sha256.Sum256(raw)

	if bot.dryRun {
		log.Printf("🧪 Would publish calendar (%d semaines a partir du %s)", calendarWeeks, monday.Format("2006-01-02"))
		bot.calendarSlot = slot
		return
	}
	if bot.publish(calendarStateFile, "Calendrier", monday.Format("2006-01-02"), hex.EncodeToString(sum[:]), func() ([]byte, string, error) {
		return bot.encodeCalendar(weeks)
	}) {
		bot.calendarSlot = slot
	}
}

// encodeCalendar joint une image par semaine. La liste "attachments" fait
// remplacer les anciennes images lors d'une modification.
func (bot *ArbitrationBot) encodeCalendar(weeks []time.Time) ([]byte, string, error) {
	type attachment struct {
		ID       int    `json:"id"`
		Filename string `json:"filename"`
	}
	files := make([]attachment, len(weeks))
	for i, week := range weeks {
		files[i] = attachment{i, "arbitrages-semaine-" + week.Format("2006-01-02") + ".png"}
	}
	payload, err := json.Marshal(map[string]any{
		"username":         "Arbitration Bot",
		"avatar_url":       arbitrationImage,
		"content":          "**Calendrier des arbitrages** · semaine en cours et " + fmt.Sprint(len(weeks)-1) + " suivantes",
		"allowed_mentions": map[string]any{"parse": []string{}},
		"attachments":      files,
	})
	if err != nil {
		return nil, "", err
	}

	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	if err := form.WriteField("payload_json", string(payload)); err != nil {
		return nil, "", err
	}
	for i, week := range weeks {
		part, err := form.CreateFormFile(fmt.Sprintf("files[%d]", i), files[i].Filename)
		if err != nil {
			return nil, "", err
		}
		if err := bot.renderCalendar(part, week); err != nil {
			return nil, "", err
		}
	}
	if err := form.Close(); err != nil {
		return nil, "", err
	}
	return body.Bytes(), form.FormDataContentType(), nil
}

type calendarFonts struct{ title, head, text, strong, small font.Face }

func loadCalendarFonts() (*calendarFonts, error) {
	regular, err := opentype.Parse(goregular.TTF)
	if err != nil {
		return nil, err
	}
	bold, err := opentype.Parse(gobold.TTF)
	if err != nil {
		return nil, err
	}
	fonts := &calendarFonts{}
	for _, f := range []struct {
		dst  *font.Face
		src  *opentype.Font
		size float64
	}{
		{&fonts.title, bold, 44}, {&fonts.head, bold, 22},
		{&fonts.text, regular, 23}, {&fonts.strong, bold, 23}, {&fonts.small, bold, 19},
	} {
		if *f.dst, err = opentype.NewFace(f.src, &opentype.FaceOptions{Size: f.size, DPI: 72, Hinting: font.HintingFull}); err != nil {
			return nil, err
		}
	}
	return fonts, nil
}

// renderCalendar dessine une semaine, a la hauteur de son jour le plus charge :
// aucune mission n'est coupee.
func (bot *ArbitrationBot) renderCalendar(w io.Writer, monday time.Time) error {
	fonts, err := loadCalendarFonts()
	if err != nil {
		return err
	}
	days := bot.calendarWeek(monday)
	rows := calMinRows
	for _, missions := range days {
		rows = max(rows, len(missions))
	}
	height := rows*calLine + 24
	total := calHeader + height + 52

	img := image.NewRGBA(image.Rect(0, 0, 2*calMargin+7*calCellW+6*calGap, total))
	fill(img, img.Bounds(), calBackground)

	write(img, fonts.title, calText, calMargin, 66, "Arbitrages · "+weekLabel(monday))
	x := img.Bounds().Dx() - calMargin
	for i := len(bot.config.PingTiers) - 1; i >= 0; i-- {
		tier := strings.ToUpper(bot.config.PingTiers[i])
		x -= textWidth(fonts.head, tier)
		write(img, fonts.head, calText, x, 60, tier)
		x -= 26
		fill(img, image.Rect(x, 44, x+16, 60), tierColor(tier))
		x -= 28
	}
	for i, missions := range days {
		left := calMargin + i*(calCellW+calGap)
		write(img, fonts.head, calText, left+14, calHeader-18, fmt.Sprintf("%s %d", calDays[i], monday.AddDate(0, 0, i).Day()))
		background := calCell
		if i >= 5 {
			background = calWeekend
		}
		fill(img, image.Rect(left, calHeader, left+calCellW, calHeader+height), background)

		for row, m := range missions {
			y := calHeader + 36 + row*calLine
			face := fonts.text
			if m.Tier == "S" {
				face = fonts.strong
			}
			fill(img, image.Rect(left, y-21, left+5, y+5), tierColor(m.Tier))
			write(img, fonts.text, calMuted, left+16, y, fmt.Sprintf("%02dh", m.Hour))
			write(img, face, tierColor(m.Tier), left+66, y, m.Node)
		}
	}
	write(img, fonts.small, calMuted, calMargin, total-16, "Heures françaises · chaque mission dure 1 h")
	return png.Encode(w, img)
}

func (bot *ArbitrationBot) writeCalendar(value string) error {
	day, err := time.ParseInLocation("2006-01-02", value, planningZone)
	if err != nil {
		return err
	}
	monday := weekOf(day)
	name := "calendrier-" + monday.Format("2006-01-02") + ".png"
	file, err := os.Create(name)
	if err != nil {
		return err
	}
	defer file.Close()
	if err := bot.renderCalendar(file, monday); err != nil {
		return err
	}
	log.Printf("🗓️ %s ecrit", name)
	return file.Close()
}

func fill(img draw.Image, r image.Rectangle, c color.Color) {
	draw.Draw(img, r, image.NewUniform(c), image.Point{}, draw.Src)
}

func write(img draw.Image, face font.Face, c color.Color, x, y int, text string) {
	d := font.Drawer{Dst: img, Src: image.NewUniform(c), Face: face, Dot: fixed.P(x, y)}
	d.DrawString(text)
}

func textWidth(face font.Face, text string) int {
	return font.MeasureString(face, text).Ceil()
}

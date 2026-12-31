package main

import (
	"bytes"
	_ "embed"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"strings"
	"sync"

	"golang.org/x/image/font"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/math/fixed"
	"golang.org/x/image/vector"
	_ "golang.org/x/image/webp" // format des icones

	xdraw "golang.org/x/image/draw"
)

// Noto Sans (licence OFL, fonts/OFL.txt), reduite aux caracteres latins.
var (
	//go:embed fonts/NotoSans-Bold.ttf
	fontBoldTTF []byte
	//go:embed fonts/NotoSans-Regular.ttf
	fontRegularTTF []byte

	parseFonts = sync.OnceValues(func() ([2]*opentype.Font, error) {
		bold, err := opentype.Parse(fontBoldTTF)
		if err != nil {
			return [2]*opentype.Font{}, err
		}
		regular, err := opentype.Parse(fontRegularTTF)
		return [2]*opentype.Font{bold, regular}, err
	})
)

const (
	cardWidth  = 1000
	cardMargin = 28
	cardGap    = 16
)

var (
	cardBack  = color.NRGBA{0x17, 0x18, 0x1D, 0xFF}
	cardTile  = color.NRGBA{0x26, 0x28, 0x30, 0xFF}
	cardText  = color.NRGBA{0xF4, 0xF5, 0xF8, 0xFF}
	cardMuted = color.NRGBA{0xA6, 0xAB, 0xB8, 0xFF}
)

// card est une image en cours de dessin, dans la couleur de son module.
type card struct {
	img    *image.NRGBA
	accent color.NRGBA
	fonts  [2]*opentype.Font
	faces  map[[2]int]font.Face
}

func newCard(width, height, accent int) (*card, error) {
	fonts, err := parseFonts()
	if err != nil {
		return nil, err
	}
	c := &card{
		img:    image.NewNRGBA(image.Rect(0, 0, width, height)),
		accent: color.NRGBA{uint8(accent >> 16), uint8(accent >> 8), uint8(accent), 0xFF},
		fonts:  fonts,
		faces:  map[[2]int]font.Face{},
	}
	draw.Draw(c.img, c.img.Bounds(), image.NewUniform(cardBack), image.Point{}, draw.Src)
	return c, nil
}

func (c *card) png() []byte {
	var out bytes.Buffer
	if err := png.Encode(&out, c.img); err != nil {
		return nil
	}
	return out.Bytes()
}

func (c *card) face(size int, bold bool) font.Face {
	key := [2]int{size, 1}
	if bold {
		key[1] = 0
	}
	if c.faces[key] == nil {
		// NewFace n'echoue que sur des options invalides, constantes ici.
		c.faces[key], _ = opentype.NewFace(c.fonts[key[1]], &opentype.FaceOptions{Size: float64(size), DPI: 72, Hinting: font.HintingNone})
	}
	return c.faces[key]
}

func (c *card) width(text string, size int, bold bool) int {
	return font.MeasureString(c.face(size, bold), text).Ceil()
}

func (c *card) write(x, y int, text string, size int, bold bool, col color.Color) {
	d := font.Drawer{Dst: c.img, Src: image.NewUniform(col), Face: c.face(size, bold), Dot: fixed.P(x, y)}
	d.DrawString(text)
}

// wrap coupe un texte en lignes au plus larges de max.
func (c *card) wrap(text string, size, max int) []string {
	var lines []string
	line := ""
	for _, word := range strings.Fields(text) {
		next := strings.TrimSpace(line + " " + word)
		if line != "" && c.width(next, size, true) > max {
			lines = append(lines, line)
			next = word
		}
		line = next
	}
	return append(lines, line)
}

// label centre un texte gras dans r, sur deux lignes au plus. Il rapetisse
// plutot que de deborder ou d'etre coupe.
func (c *card) label(r image.Rectangle, text string, size int) {
	lines := c.wrap(text, size, r.Dx())
	for size > 14 && !c.fits(lines, size, r.Dx()) {
		size--
		lines = c.wrap(text, size, r.Dx())
	}
	height := size * 5 / 4
	y := r.Min.Y + (r.Dy()-len(lines)*height)/2 + size
	for _, line := range lines {
		c.write(r.Min.X+(r.Dx()-c.width(line, size, true))/2, y, line, size, true, cardText)
		y += height
	}
}

func (c *card) fits(lines []string, size, max int) bool {
	for _, line := range lines {
		if c.width(line, size, true) > max {
			return false
		}
	}
	return len(lines) <= 2
}

func (c *card) rounded(r image.Rectangle, radius float32, src image.Image) {
	w, h := float32(r.Dx()), float32(r.Dy())
	const k = 0.5523 // approximation d'un quart de cercle par une courbe de Bezier
	q := radius * (1 - k)
	v := vector.NewRasterizer(r.Dx(), r.Dy())
	v.MoveTo(radius, 0)
	v.LineTo(w-radius, 0)
	v.CubeTo(w-q, 0, w, q, w, radius)
	v.LineTo(w, h-radius)
	v.CubeTo(w, h-q, w-q, h, w-radius, h)
	v.LineTo(radius, h)
	v.CubeTo(q, h, 0, h-q, 0, h-radius)
	v.LineTo(0, radius)
	v.CubeTo(0, q, q, 0, radius, 0)
	v.ClosePath()
	v.Draw(c.img, r, src, image.Point{})
}

// tile dessine une case. Le halo derriere l'icone garde lisibles les armes
// noires sur le fond sombre.
func (c *card) tile(r image.Rectangle, glows ...image.Rectangle) {
	fill := image.NewNRGBA(image.Rect(0, 0, r.Dx(), r.Dy()))
	draw.Draw(fill, fill.Bounds(), image.NewUniform(cardTile), image.Point{}, draw.Src)
	halo := mix(c.accent, color.NRGBA{0xFF, 0xFF, 0xFF, 0xFF}, 0.35)
	for _, g := range glows {
		g = g.Sub(r.Min)
		cx, cy := float64(g.Min.X+g.Max.X)/2, float64(g.Min.Y+g.Max.Y)/2
		radius := float64(g.Dx()) * 0.62
		for y := range r.Dy() {
			for x := range r.Dx() {
				dx, dy := (float64(x)-cx)/radius, (float64(y)-cy)/radius
				if d := dx*dx + dy*dy; d < 1 {
					fill.SetNRGBA(x, y, mix(fill.NRGBAAt(x, y), halo, 0.42*(1-d)*(1-d)))
				}
			}
		}
	}
	c.rounded(r, 18, fill)
}

func mix(a, b color.NRGBA, t float64) color.NRGBA {
	f := func(x, y uint8) uint8 { return uint8(float64(x)*(1-t) + float64(y)*t + 0.5) }
	return color.NRGBA{f(a.R, b.R), f(a.G, b.G), f(a.B, b.B), 0xFF}
}

// icon centre une icone dans r sans la deformer. Une icone absente laisse la
// case vide : le nom ecrit dessous porte deja l'information.
func (c *card) icon(r image.Rectangle, name string) {
	src, _, err := image.Decode(bytes.NewReader(iconData(name)))
	if err != nil {
		return
	}
	c.place(r, src, nil)
}

// portrait est une icone de Warframe, coupee a la taille : le bas se fond dans
// la case au lieu de s'arreter net.
func (c *card) portrait(r image.Rectangle, name string) {
	src, _, err := image.Decode(bytes.NewReader(iconData(name)))
	if err != nil {
		return
	}
	b := src.Bounds()
	mask := image.NewAlpha(b)
	fade := max(b.Dy()/5, 1)
	for y := b.Min.Y; y < b.Max.Y; y++ {
		alpha := uint8(min(255, (b.Max.Y-1-y)*255/fade))
		for x := b.Min.X; x < b.Max.X; x++ {
			mask.SetAlpha(x, y, color.Alpha{A: alpha})
		}
	}
	c.place(r, src, mask)
}

func (c *card) place(r image.Rectangle, src image.Image, mask *image.Alpha) {
	b := src.Bounds()
	scale := min(float64(r.Dx())/float64(b.Dx()), float64(r.Dy())/float64(b.Dy()))
	w, h := int(float64(b.Dx())*scale), int(float64(b.Dy())*scale)
	at := image.Pt(r.Min.X+(r.Dx()-w)/2, r.Min.Y+(r.Dy()-h)/2)
	var options *xdraw.Options
	if mask != nil {
		options = &xdraw.Options{SrcMask: mask, SrcMaskP: b.Min}
	}
	xdraw.CatmullRom.Scale(c.img, image.Rectangle{Min: at, Max: at.Add(image.Pt(w, h))}, src, b, xdraw.Over, options)
}

// heading ecrit un titre de section, precede d'un trait a la couleur du module.
func (c *card) heading(y int, title, detail string) {
	c.rounded(image.Rect(cardMargin, y, cardMargin+7, y+34), 3, image.NewUniform(c.accent))
	c.write(cardMargin+22, y+28, title, 30, true, cardText)
	c.write(cardMargin+22+c.width(title, 30, true)+14, y+28, detail, 26, false, cardMuted)
}

// column est la i-eme de n cases egales sur la largeur de la carte.
func (c *card) column(i, n, top, height int) image.Rectangle {
	w := (c.img.Bounds().Dx() - 2*cardMargin - (n-1)*cardGap) / n
	x := cardMargin + i*(w+cardGap)
	return image.Rect(x, top, x+w, top+height)
}

func circuitCard(c *Circuit) []byte {
	const frameTop, frameH, weaponTop, weaponH = 78, 300, 454, 214
	img, err := newCard(cardWidth, weaponTop+weaponH+cardMargin, colorCircuit)
	if err != nil {
		return nil
	}
	img.heading(26, "Normal", "Warframes")
	for i, name := range c.Normal {
		r := img.column(i, len(c.Normal), frameTop, frameH)
		box := image.Rect(r.Min.X+12, r.Min.Y+14, r.Max.X-12, r.Max.Y-52)
		img.tile(r, box)
		img.portrait(box, "f_"+iconSlug(name))
		img.label(image.Rect(r.Min.X+10, r.Max.Y-56, r.Max.X-10, r.Max.Y-6), name, 32)
	}
	img.heading(402, "Route de l'Acier", "Adaptateurs Incarnon")
	for i, name := range c.Hard {
		r := img.column(i, len(c.Hard), weaponTop, weaponH)
		box := image.Rect(r.Min.X+16, r.Min.Y+14, r.Max.X-16, r.Max.Y-62)
		img.tile(r, box)
		img.icon(box, "w_"+iconSlug(name))
		img.label(image.Rect(r.Min.X+8, r.Max.Y-60, r.Max.X-8, r.Max.Y-6), name, 27)
	}
	return img.png()
}

func acrithisCard(a *Acrithis) []byte {
	const rowH = 112
	img, err := newCard(cardWidth, 2*cardMargin+len(a.Offers)*(rowH+cardGap)-cardGap, colorAcrithis)
	if err != nil {
		return nil
	}
	for i, offer := range a.Offers {
		r := img.column(0, 1, cardMargin+i*(rowH+cardGap), rowH)
		box := image.Rect(r.Min.X+22, r.Min.Y+10, r.Min.X+130, r.Max.Y-10)
		img.tile(r, box)
		img.icon(box, offer.Icon)

		pill := image.Rect(r.Max.X-168, r.Min.Y+24, r.Max.X-22, r.Max.Y-24)
		img.rounded(pill, 32, image.NewUniform(mix(cardTile, img.accent, 0.45)))
		img.icon(image.Rect(pill.Min.X+14, pill.Min.Y+9, pill.Min.X+60, pill.Max.Y-9), "i_pathos")
		price := thousands(offer.Price)
		img.write(pill.Min.X+72, pill.Min.Y+45, price, 36, true, cardText)

		name := offer.Name
		if offer.Quantity > 1 {
			name = thousands(offer.Quantity) + " " + name
		}
		size, room := 32, pill.Min.X-20-(box.Max.X+26)
		for size > 16 && img.width(name, size, true) > room {
			size--
		}
		img.write(box.Max.X+26, r.Min.Y+rowH/2+size/3, name, size, true, cardText)
	}
	return img.png()
}

// rewardsCard montre chaque date a recompenses et ses choix, trois dates par
// ligne : Discord borne la hauteur, une carte plus haute serait reduite.
func rewardsCard(days []CalendarDay) []byte {
	const tileH, perRow = 246, 3
	rows := (len(days) + perRow - 1) / perRow
	if rows == 0 {
		return nil
	}
	img, err := newCard(1400, 2*cardMargin+rows*(tileH+cardGap)-cardGap, colorCalendar)
	if err != nil {
		return nil
	}
	for i, day := range days {
		r := img.column(i%perRow, perRow, cardMargin+i/perRow*(tileH+cardGap), tileH)
		n := len(day.Events)
		half := func(j int) image.Rectangle {
			w := r.Dx() / n
			return image.Rect(r.Min.X+j*w, r.Min.Y+50, r.Min.X+(j+1)*w, r.Max.Y)
		}
		boxes := make([]image.Rectangle, n)
		for j := range boxes {
			h := half(j)
			mid := (h.Min.X + h.Max.X) / 2
			boxes[j] = image.Rect(mid-56, h.Min.Y+4, mid+56, h.Min.Y+116)
		}
		img.tile(r, boxes...)
		img.write(r.Min.X+20, r.Min.Y+38, dateFR(day.Date), 27, true, mix(img.accent, cardText, 0.25))
		for j, e := range day.Events {
			h := half(j)
			img.icon(boxes[j], e.Icon)
			img.label(image.Rect(h.Min.X+10, h.Max.Y-74, h.Max.X-10, h.Max.Y-8), e.Title, 25)
			if j > 0 {
				img.write(h.Min.X-img.width("ou", 24, false)/2, boxes[j].Min.Y+66, "ou", 24, false, cardMuted)
			}
		}
	}
	return img.png()
}

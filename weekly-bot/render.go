package main

import (
	"embed"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Les icones sont embarquees dans le binaire et jointes au message : aucun
// serveur d'images tiers n'intervient a l'affichage.
//
//go:embed icons
var icons embed.FS

const (
	colorCircuit  = 0x35B8A6
	colorCalendar = 0xE8743B
	colorAcrithis = 0x9B59B6
)

const (
	flagComponentsV2 = 1 << 15

	componentSection   = 9
	componentText      = 10
	componentThumbnail = 11
	componentGallery   = 12
	componentSeparator = 14
	componentContainer = 17
)

type DiscordWebhook struct {
	Username        string          `json:"username,omitempty"`
	Flags           int             `json:"flags"`
	Components      []Component     `json:"components"`
	AllowedMentions AllowedMentions `json:"allowed_mentions"`
}

// AllowedMentions limite les mentions au role configure.
type AllowedMentions struct {
	Parse []string `json:"parse"`
	Roles []string `json:"roles,omitempty"`
}

// Component est un bloc de mise en page Discord (« composants v2 »). Un webhook
// peut en envoyer tant qu'aucun n'est cliquable.
type Component struct {
	Type        int           `json:"type"`
	Content     string        `json:"content,omitempty"`
	AccentColor int           `json:"accent_color,omitempty"`
	Components  []Component   `json:"components,omitempty"`
	Accessory   *Component    `json:"accessory,omitempty"`
	Media       *MediaLink    `json:"media,omitempty"`
	Items       []GalleryItem `json:"items,omitempty"`
}

type GalleryItem struct {
	Media       MediaLink `json:"media"`
	Description string    `json:"description,omitempty"`
}

type MediaLink struct {
	URL string `json:"url"`
}

type Attachment struct {
	Name string
	Data []byte
}

// Message est un bloc encadre et les images qu'il reference.
type Message struct {
	Accent int
	Blocks []Component
	Files  []Attachment
	Loots  []string // objets annonces, cles de loot_roles
}

func newMessage(accent int, icon, title, subtitle string) *Message {
	m := &Message{Accent: accent}
	text := Component{Type: componentText, Content: "## " + title + "\n" + subtitle}
	if data := iconData(icon); data != nil {
		m.Blocks = append(m.Blocks, Component{
			Type:       componentSection,
			Components: []Component{text},
			Accessory:  &Component{Type: componentThumbnail, Media: m.attach(icon+".png", data)},
		})
	} else {
		m.Blocks = append(m.Blocks, text)
	}
	return m
}

func (m *Message) attach(name string, data []byte) *MediaLink {
	m.Files = append(m.Files, Attachment{Name: name, Data: data})
	return &MediaLink{URL: "attachment://" + name}
}

// image ajoute une carte. alt en donne le contenu aux lecteurs d'ecran ; sans
// carte, il devient le texte du message, qui ne part donc jamais vide.
func (m *Message) image(name string, data []byte, alt string) {
	if len(data) == 0 {
		m.text(alt)
		return
	}
	if r := []rune(alt); len(r) > 1024 {
		alt = string(r[:1023]) + "…"
	}
	link := m.attach(name, data)
	m.Blocks = append(m.Blocks, Component{Type: componentGallery, Items: []GalleryItem{{Media: *link, Description: alt}}})
}

func (m *Message) text(content string) {
	m.Blocks = append(m.Blocks, Component{Type: componentText, Content: content})
}

// section ajoute un titre et des lignes sous un trait de separation. Vide, elle
// n'apparait pas.
func (m *Message) section(title string, lines []string) {
	if len(lines) == 0 {
		return
	}
	m.Blocks = append(m.Blocks, Component{Type: componentSeparator})
	m.text("### " + title + "\n" + strings.Join(lines, "\n"))
}

func (m *Message) container() Component {
	return Component{Type: componentContainer, AccentColor: m.Accent, Components: m.Blocks}
}

// textLimit est le total de texte permis par Discord dans un message.
const textLimit = 4000

// trim retire les derniers blocs de texte tant que le total depasse la limite :
// un message incomplet vaut mieux qu'un message refuse chaque quart d'heure.
func (m *Message) trim() {
	total := 0
	for i, block := range m.Blocks {
		if block.Type != componentText {
			continue
		}
		r := []rune(block.Content)
		room := max(textLimit-200-total, 1)
		if len(r) > room {
			m.Blocks[i].Content = string(r[:room-1]) + "…"
			r = r[:room]
		}
		total += len(r)
	}
}

// iconSlug transforme un nom affiche en nom de fichier : "Ack & Brunt" devient
// "ackbrunt".
func iconSlug(name string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(name) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func iconData(name string) []byte {
	for _, ext := range []string{".webp", ".png"} {
		if data, err := icons.ReadFile("icons/" + name + ext); err == nil {
			return data
		}
	}
	return nil
}

func renderCircuit(c *Circuit) *Message {
	m := newMessage(colorCircuit, "t_circuit", "Le Circuit", fmt.Sprintf("Prochaine rotation <t:%d:R>", c.Expiry.Unix()))
	m.image("circuit.png", circuitCard(c), "Normal, Warframes : "+strings.Join(c.Normal, ", ")+
		". Route de l'Acier, Incarnons : "+strings.Join(c.Hard, ", ")+".")
	for _, name := range append(append([]string{}, c.Normal...), c.Hard...) {
		m.Loots = append(m.Loots, iconSlug(name))
	}
	return m
}

var monthsFR = [...]string{"janv.", "févr.", "mars", "avr.", "mai", "juin", "juil.", "août", "sept.", "oct.", "nov.", "déc."}

func dateFR(t time.Time) string {
	return fmt.Sprintf("%d %s", t.Day(), monthsFR[t.Month()-1])
}

func renderCalendar(c *Calendar) *Message {
	title := "Calendrier 1999"
	if c.Season != "" {
		title += " · " + c.Season
	}
	m := newMessage(colorCalendar, "t_calendar", title, fmt.Sprintf("Prochaine saison <t:%d:R>", c.Expiry.Unix()))

	var challenges, upgrades, alt []string
	var rewards []CalendarDay
	for _, day := range c.Days {
		date := dateFR(day.Date)
		var prizes []CalendarEvent
		var names, choices []string
		for _, e := range day.Events {
			switch e.Kind {
			case "challenge":
				challenges = append(challenges, fmt.Sprintf("**%s** · %s", date, orTitle(e)))
			case "reward":
				prizes = append(prizes, e)
				names = append(names, e.Title)
				if e.Icon != "" {
					m.Loots = append(m.Loots, lootOfIcon(e.Icon))
				}
			case "upgrade":
				choices = append(choices, fmt.Sprintf("- **%s** : %s", e.Title, orTitle(e)))
			}
		}
		if len(prizes) > 0 {
			rewards = append(rewards, CalendarDay{Date: day.Date, Events: prizes})
			alt = append(alt, date+" : "+strings.Join(names, " ou "))
		}
		if len(choices) > 0 {
			upgrades = append(upgrades, "**"+date+"**\n"+strings.Join(choices, "\n"))
		}
	}
	if len(rewards) > 0 {
		m.text("### Récompenses au choix")
		m.image("recompenses.png", rewardsCard(rewards), strings.Join(alt, "\n"))
	}
	m.section("Défis", challenges)
	m.section("Bonus au choix", upgrades)
	m.trim()
	return m
}

func orTitle(e CalendarEvent) string {
	if e.Desc != "" {
		return e.Desc
	}
	return e.Title
}

func renderAcrithis(a *Acrithis) *Message {
	m := newMessage(colorAcrithis, "t_acrithis", "Acrithis · Stock de la semaine", fmt.Sprintf("Prochaine rotation <t:%d:R>", a.Expiry.Unix()))
	var alt []string
	for _, offer := range a.Offers {
		alt = append(alt, fmt.Sprintf("%s %s : %d Pinces de Pathos", thousands(offer.Quantity), offer.Name, offer.Price))
		m.Loots = append(m.Loots, offer.Loots...)
	}
	m.image("stock.png", acrithisCard(a), strings.Join(alt, "\n"))
	m.text("-# Prix en Pinces de Pathos · relevé par les joueurs le " + a.Observed.Format("02/01/2006") + " · wiki.warframe.com")
	return m
}

func thousands(n int) string {
	s := strconv.Itoa(n)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + " " + s[i:]
	}
	return s
}

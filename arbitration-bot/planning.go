package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
	_ "time/tzdata" // le fuseau doit exister meme sans zoneinfo sur la machine
)

// Planning : un message unique, dans son propre salon, que le bot modifie a
// chaque nouveau creneau. A minuit, heure francaise, il est republie et
// l'ancien supprime, pour signaler le salon comme non lu. Il ne mentionne
// jamais personne.
const (
	planningStateFile = "planning_state.json"

	planningNearHours = 24
	planningFarHours  = 12

	// Limite Discord d'une description d'embed.
	embedDescriptionLimit = 4096
)

var planningZone = mustLoadZone("Europe/Paris")

func mustLoadZone(name string) *time.Location {
	zone, err := time.LoadLocation(name)
	if err != nil {
		panic(err)
	}
	return zone
}

var errPlanningMessageGone = errors.New("message du planning introuvable")

// planningState survit aux redemarrages : sans l'identifiant du message, chaque
// relance du service en publierait un nouveau.
type planningState struct {
	WebhookID string `json:"webhook_id"`
	MessageID string `json:"message_id"`
	Hash      string `json:"hash"`
	Day       string `json:"day,omitempty"`   // jour ou mois francais de publication
	Stale     string `json:"stale,omitempty"` // ancien message restant a supprimer
}

type planningPayload struct {
	DiscordWebhook
	AllowedMentions struct {
		Parse []string `json:"parse"`
	} `json:"allowed_mentions"`
}

// updatePlanning publie ou modifie le planning. Un echec est retente au
// prochain passage : le creneau n'est memorise qu'une fois Discord a jour.
func (bot *ArbitrationBot) updatePlanning() {
	if bot.config.PlanningWebhookURL == "" {
		return
	}

	idx := bot.indexAt(bot.now().Unix())
	if idx < 0 {
		return
	}
	slot := bot.schedule[idx].Start
	if slot == bot.planningSlot {
		return
	}

	description := bot.planningDescription(idx)
	payload := planningPayload{DiscordWebhook: DiscordWebhook{
		Username:  "Arbitration Bot",
		AvatarURL: arbitrationImage,
		Embeds: []DiscordEmbed{{
			Author:      &DiscordEmbedAuthor{Name: "Planning des arbitrages", IconURL: vitusEssenceIcon},
			Description: description,
			Color:       0xD4AF37,
			Footer:      &DiscordEmbedFooter{Text: "Warframe · Arbitrages · mis à jour chaque heure"},
		}},
	}}
	payload.AllowedMentions.Parse = []string{}

	if bot.dryRun {
		log.Printf("🧪 Would publish planning (%d caracteres):\n%s", len([]rune(description)), description)
		bot.planningSlot = slot
		return
	}

	sum := sha256.Sum256([]byte(description))
	today := time.Unix(slot, 0).In(planningZone).Format("2006-01-02")
	if bot.publish(planningStateFile, "Planning", today, hex.EncodeToString(sum[:]), func() ([]byte, string, error) {
		body, err := json.Marshal(payload)
		return body, "application/json", err
	}) {
		bot.planningSlot = slot
	}
}

// publish garde un seul message a jour dans le salon du planning : modifie tant
// que la periode dure, republie quand elle change. Renvoie false si l'envoi est
// a retenter.
func (bot *ArbitrationBot) publish(file, label, period, hash string, build func() ([]byte, string, error)) bool {
	next := planningState{WebhookID: webhookID(bot.config.PlanningWebhookURL), Hash: hash, Day: period}

	state := loadState(file)
	if state.WebhookID == next.WebhookID && state.MessageID != "" {
		next.Stale = state.Stale
		// Un etat sans periode vient d'une version anterieure : son message est
		// garde jusqu'au prochain changement.
		if state.Day == "" || state.Day == period {
			if state.Hash == hash && state.Day == period && state.Stale == "" {
				return true
			}
			next.MessageID = state.MessageID
		} else {
			if next.Stale != "" {
				// L'etat ne retient qu'une suppression en attente : la plus
				// ancienne est tentee une derniere fois.
				bot.deleteMessage(label, next.Stale)
			}
			next.Stale = state.MessageID
		}
	}

	body, contentType, err := build()
	if err != nil {
		log.Printf("⚠️ %s non genere: %v", label, err)
		return false
	}

	if next.MessageID != "" {
		_, err := bot.sendMessage(http.MethodPatch, next.MessageID, body, contentType)
		if errors.Is(err, errPlanningMessageGone) {
			log.Printf("ℹ️ %s: message supprime sur Discord, republication", label)
			next.MessageID = ""
		} else if err != nil {
			log.Printf("⚠️ %s non mis a jour, il sera retente: %v", label, err)
			return false
		}
	}
	if next.MessageID == "" {
		id, err := bot.sendMessage(http.MethodPost, "", body, contentType)
		if err != nil {
			log.Printf("⚠️ %s non publie, il sera retente: %v", label, err)
			return false
		}
		next.MessageID = id
	}

	if err := saveState(file, next); err != nil {
		log.Printf("⚠️ %s: etat non enregistre: %v", label, err)
	}
	log.Printf("🗓️ %s des arbitrages a jour", label)

	// L'ancien message ne disparait qu'une fois le nouveau publie et memorise.
	if next.Stale != "" && bot.deleteMessage(label, next.Stale) {
		next.Stale = ""
		if err := saveState(file, next); err != nil {
			log.Printf("⚠️ %s: etat non enregistre: %v", label, err)
		}
	}
	return true
}

// deleteMessage supprime un ancien message. En cas d'echec, il est retente au
// creneau suivant.
func (bot *ArbitrationBot) deleteMessage(label, id string) bool {
	_, err := bot.sendMessage(http.MethodDelete, id, nil, "application/json")
	if err != nil && !errors.Is(err, errPlanningMessageGone) {
		log.Printf("⚠️ %s: ancien message non supprime: %v", label, err)
		return false
	}
	return true
}

// planningDescription liste les missions a ping : celle en cours, les 24 h qui
// suivent, puis les 12 h d'apres.
func (bot *ArbitrationBot) planningDescription(idx int) string {
	var sections []string

	if current := bot.arbitrationAt(idx); current != nil && bot.isPingTier(bot.tierOf(current)) {
		sections = append(sections, fmt.Sprintf("**En cours**\n%s **%s** · %s · %s · fin <t:%d:R>",
			tierMarker(bot.tierOf(current)), tierLabel(bot.tierOf(current)),
			current.FullName(), current.Type+current.darkSectorShort(), current.End.Unix()))
	}

	base := bot.schedule[idx].Start
	near := base + planningNearHours*3600
	far := near + planningFarHours*3600

	sections = append(sections,
		planningSection(fmt.Sprintf("Prochaines %d h", planningNearHours), bot.planningLines(idx+1, near)),
		planningSection(fmt.Sprintf("%d h suivantes", planningFarHours), bot.planningLines(bot.indexAt(near)+1, far)),
	)

	return truncateLines(strings.Join(sections, "\n\n"), embedDescriptionLimit)
}

// planningLines rend les missions a ping de l'index from jusqu'a l'instant
// until inclus.
func (bot *ArbitrationBot) planningLines(from int, until int64) []string {
	var lines []string
	for i := from; i < len(bot.schedule) && bot.schedule[i].Start <= until; i++ {
		a := bot.arbitrationAt(i)
		if a == nil || !bot.isPingTier(bot.tierOf(a)) {
			continue
		}
		tier := bot.tierOf(a)
		lines = append(lines, fmt.Sprintf("<t:%d:t> %s **%s** · %s · %s · <t:%d:R>",
			a.Start.Unix(), tierMarker(tier), tierLabel(tier), a.FullName(), a.Type+a.darkSectorShort(), a.Start.Unix()))
	}
	return lines
}

func planningSection(title string, lines []string) string {
	if len(lines) == 0 {
		lines = []string{"Aucune mission à ping."}
	}
	return "**" + title + "**\n" + strings.Join(lines, "\n")
}

func tierMarker(tier string) string {
	switch tier {
	case "S":
		return "🟡"
	case "A":
		return "🟠"
	default:
		return "🟣"
	}
}

// truncateLines coupe entre deux lignes : une balise <t:...> tronquee
// s'afficherait en clair.
func truncateLines(text string, limit int) string {
	const more = "\n…"
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	cut := string(runes[:limit-len([]rune(more))])
	if i := strings.LastIndex(cut, "\n"); i > 0 {
		cut = cut[:i]
	}
	return cut + more
}

// sendMessage cree (POST), modifie (PATCH) ou supprime (DELETE) le message et
// renvoie son ID.
func (bot *ArbitrationBot) sendMessage(method, messageID string, body []byte, contentType string) (string, error) {
	target, err := url.Parse(bot.config.PlanningWebhookURL)
	if err != nil {
		return "", errors.New("URL du webhook de planning invalide")
	}
	if method != http.MethodPost {
		target = target.JoinPath("messages", messageID)
	} else {
		// Sans wait=true, Discord ne renvoie pas l'ID du message cree.
		query := target.Query()
		query.Set("wait", "true")
		target.RawQuery = query.Encode()
	}

	for attempt := 1; ; attempt++ {
		req, err := http.NewRequest(method, target.String(), bytes.NewReader(body))
		if err != nil {
			return "", errors.New("requete de planning invalide")
		}
		req.Header.Set("Content-Type", contentType)
		req.Header.Set("User-Agent", "Warframe-Arbitration-Bot/1.0")

		resp, err := bot.httpClient.Do(req)
		if err != nil {
			// url.Error contient l'URL, donc le jeton du webhook : jamais dans
			// les journaux.
			var urlErr *url.Error
			if errors.As(err, &urlErr) {
				err = urlErr.Err
			}
			return "", err
		}
		data, readErr := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		resp.Body.Close()

		switch {
		case resp.StatusCode == http.StatusTooManyRequests && attempt < webhookMaxAttempts:
			retryAfter := parseRetryAfter(resp.Header.Get("Retry-After"))
			log.Printf("Discord rate limit (429), nouvelle tentative dans %s", retryAfter)
			time.Sleep(retryAfter)
			continue
		case resp.StatusCode == http.StatusNotFound && method != http.MethodPost:
			return "", errPlanningMessageGone
		case resp.StatusCode < 200 || resp.StatusCode >= 300:
			return "", fmt.Errorf("webhook returned status %d", resp.StatusCode)
		case method != http.MethodPost:
			return messageID, nil
		case readErr != nil:
			return "", readErr
		}

		var created struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(data, &created); err != nil || created.ID == "" {
			return "", errors.New("reponse Discord sans identifiant de message")
		}
		return created.ID, nil
	}
}

// webhookID extrait l'identifiant public de /api/webhooks/<id>/<jeton>, pour
// reconnaitre un changement de salon sans ecrire le jeton sur disque.
func webhookID(raw string) string {
	parsed, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	parts := strings.Split(strings.Trim(parsed.Path, "/"), "/")
	if len(parts) < 2 {
		return ""
	}
	return parts[len(parts)-2]
}

func loadState(file string) planningState {
	var state planningState
	raw, err := os.ReadFile(file)
	if err != nil {
		return state
	}
	if err := json.Unmarshal(raw, &state); err != nil {
		log.Printf("⚠️ %s illisible, un nouveau message sera publie", file)
		return planningState{}
	}
	return state
}

func saveState(file string, state planningState) error {
	raw, err := json.Marshal(state)
	if err != nil {
		return err
	}
	tmp := file + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, file)
}

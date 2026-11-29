package main

// Diffusion des incidents.
//
// `broadcast: true` diffuse un resume d'une ligne dans tous les salons, et le
// rapport complet dans le salon de surveillance.
//
// Ce reglage a fait un aller-retour le 2026-08-21, et la raison compte : il
// avait ete coupe parce que le watchdog produisait 8 alertes en 19 heures,
// toutes causees par les deux sondes qui ne mesurent que la source primaire.
// Une fois ces sondes requalifiees (voir consistency.go), le meme historique
// donne **zero alerte** — la diffusion est redevenue supportable, donc utile.
//
// La lecon n'est pas « diffuser ou non » mais : **ce qui rend une alerte
// insupportable, c'est qu'elle soit fausse, pas qu'elle soit large.**
//
// Une nuance evite le ridicule : plusieurs webhooks pointent deja vers le
// meme salon (voidtrader et hotfix partagent le leur). Diffuser par webhook
// posterait deux fois au meme endroit. On resout donc chaque webhook vers son
// channel_id — un GET sur l'URL du webhook renvoie ses metadonnees — et on ne
// garde qu'un webhook par salon distinct.

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"sort"
	"strings"
	"time"
)

type DiscordWebhook struct {
	Content         string           `json:"content,omitempty"`
	Username        string           `json:"username,omitempty"`
	AvatarURL       string           `json:"avatar_url,omitempty"`
	Embeds          []DiscordEmbed   `json:"embeds,omitempty"`
	AllowedMentions *AllowedMentions `json:"allowed_mentions,omitempty"`
}

// AllowedMentions neutralise les mentions. Le watchdog ne pingue personne : une
// alerte technique qui reveille tout un serveur se fait couper en deux jours.
type AllowedMentions struct {
	Parse []string `json:"parse"`
}

type DiscordEmbed struct {
	Author      *DiscordEmbedAuthor `json:"author,omitempty"`
	Title       string              `json:"title,omitempty"`
	Description string              `json:"description,omitempty"`
	Color       int                 `json:"color,omitempty"`
	Footer      *DiscordEmbedFooter `json:"footer,omitempty"`
	Timestamp   string              `json:"timestamp,omitempty"`
}

type DiscordEmbedAuthor struct {
	Name    string `json:"name"`
	IconURL string `json:"icon_url,omitempty"`
}

type DiscordEmbedFooter struct {
	Text    string `json:"text"`
	IconURL string `json:"icon_url,omitempty"`
}

// broadcastTarget est un salon distinct et le webhook retenu pour l'atteindre.
// Home marque le salon de surveillance, seul a recevoir le rapport complet.
type broadcastTarget struct {
	Name      string
	URL       string
	ChannelID string
	Home      bool
}

// namedWebhook associe le nom de la variable d'environnement a son URL.
type namedWebhook struct {
	Name string
	URL  string
}

// collectWebhooks releve toutes les variables *_WEBHOOK_URL de l'environnement.
// Aucune liste codee en dur : un bot ajoute plus tard est surveille sans qu'on
// ait a y penser, ce qui est precisement le genre d'oubli qui laisse un canal
// muet pendant des mois.
func collectWebhooks() []namedWebhook {
	var found []namedWebhook

	for _, entry := range os.Environ() {
		parts := strings.SplitN(entry, "=", 2)
		if len(parts) != 2 {
			continue
		}
		key, value := parts[0], parts[1]

		if !strings.HasSuffix(key, "_WEBHOOK_URL") || value == "" {
			continue
		}
		if !strings.HasPrefix(value, "https://discord.com/api/webhooks/") {
			continue
		}
		// Un placeholder n'est pas un webhook. Le projet a deja perdu des mois
		// de notifications sur ce motif exact.
		if strings.Contains(value, "YOUR_") {
			continue
		}

		found = append(found, namedWebhook{
			Name: strings.ToLower(strings.TrimSuffix(key, "_WEBHOOK_URL")),
			URL:  value,
		})
	}

	sort.Slice(found, func(i, j int) bool { return found[i].Name < found[j].Name })
	return found
}

// resolveChannels interroge chaque webhook pour connaitre son salon, puis n'en
// retient qu'un par salon. Le canal propre du watchdog est prioritaire.
func (bot *WatchdogBot) resolveChannels(ctx context.Context) {
	seen := make(map[string]bool)
	var targets []broadcastTarget

	add := func(name, url string, home bool) {
		channelID, err := bot.webhookChannel(ctx, url)
		if err != nil {
			// Injoignable maintenant ne veut pas dire invalide : on garde la
			// cible, la sonde webhook dira si elle est vraiment morte.
			log.Printf("⚠️  salon de %s non resolu (%v), cible conservee", name, err)
			channelID = "inconnu:" + name
		}
		if seen[channelID] {
			return
		}
		seen[channelID] = true
		targets = append(targets, broadcastTarget{Name: name, URL: url, ChannelID: channelID, Home: home})
	}

	// Le salon de surveillance est ajoute en premier : s'il partage son salon
	// avec un autre bot, c'est la version detaillee qui gagne.
	if bot.config.WebhookURL != "" {
		add("watchdog", bot.config.WebhookURL, true)
	}

	if bot.config.Broadcast {
		for _, w := range collectWebhooks() {
			if w.URL == bot.config.WebhookURL {
				continue
			}
			add(w.Name, w.URL, false)
		}
	}

	bot.channels = targets

	names := make([]string, 0, len(targets))
	for _, t := range targets {
		suffix := ""
		if t.Home {
			suffix = " (detaille)"
		}
		names = append(names, t.Name+suffix)
	}
	log.Printf("📡 diffusion vers %d salon(s) distinct(s): %s", len(targets), strings.Join(names, ", "))
}

func (bot *WatchdogBot) webhookChannel(ctx context.Context, url string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", userAgent)

	resp, err := bot.httpClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("statut %d", resp.StatusCode)
	}

	var meta struct {
		ChannelID string `json:"channel_id"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&meta); err != nil {
		return "", err
	}
	if meta.ChannelID == "" {
		return "", fmt.Errorf("channel_id absent")
	}
	return meta.ChannelID, nil
}

// broadcast envoie le rapport complet au salon de surveillance et, si la
// diffusion est activee, un resume aux autres. Un echec sur un salon n'empeche
// pas les autres : c'est le seul message du systeme qui doit passer coute que
// coute.
//
// Le parametre `critical` a disparu le 2026-08-22 : il forcait la diffusion
// partout meme avec broadcast=false, comportement supprime quand « false » est
// devenu sans exception. Le garder aurait laisse croire a une nuance qui
// n'existe plus.
func (bot *WatchdogBot) broadcast(ctx context.Context, detailed, simple DiscordEmbed) {
	wrap := func(embed DiscordEmbed) DiscordWebhook {
		return DiscordWebhook{
			Username:        "Watchdog",
			AvatarURL:       watchdogIcon,
			Embeds:          []DiscordEmbed{embed},
			AllowedMentions: &AllowedMentions{Parse: []string{}},
		}
	}

	targets := bot.channels
	if len(targets) == 0 {
		log.Println("❌ incident detecte mais aucun salon joignable — rien n'a pu etre annonce")
		return
	}

	// Aucun salon de surveillance configure : le rapport complet irait nulle
	// part. On le sert partout plutot que de perdre l'information.
	hasHome := false
	for _, t := range targets {
		if t.Home {
			hasHome = true
			break
		}
	}

	if bot.dryRun {
		full, _ := json.MarshalIndent(wrap(detailed), "", "  ")
		short, _ := json.MarshalIndent(wrap(simple), "", "  ")
		fmt.Printf("🧪 Salon de surveillance (detaille):\n%s\n", full)
		fmt.Printf("🧪 %d autre(s) salon(s) (resume):\n%s\n", len(targets)-1, short)
		return
	}

	// broadcast=false veut dire « uniquement le salon de surveillance », y
	// compris pour une panne franche. Demande explicitement le 2026-08-21 :
	// les salons de contenu de jeu ne doivent plus recevoir d'alerte du tout.
	if !bot.config.Broadcast {
		targets = targets[:1]
	}

	sent, failed := 0, 0
	for _, t := range targets {
		embed := simple
		if t.Home || !hasHome {
			embed = detailed
		}
		if err := bot.sendDiscordWebhook(ctx, t.URL, wrap(embed)); err != nil {
			log.Printf("❌ diffusion vers %s echouee: %v", t.Name, err)
			failed++
			continue
		}
		sent++
	}

	log.Printf("📣 incident diffuse dans %d/%d salons (%d echecs)", sent, len(targets), failed)
}

func (bot *WatchdogBot) sendDiscordWebhook(ctx context.Context, webhookURL string, payload DiscordWebhook) error {
	jsonData, err := json.Marshal(payload)
	if err != nil {
		return err
	}

	// Le 429 est retente en respectant Retry-After. parseRetryAfter rejette
	// NaN/Inf/negatif : convertis en Duration ils debordent vers une valeur
	// negative, et time.Sleep rend la main aussitot — la temporisation
	// deviendrait une boucle a chaud contre un serveur qui demande justement
	// de ralentir.
	for attempt := 1; ; attempt++ {
		req, err := http.NewRequestWithContext(ctx, "POST", webhookURL, bytes.NewReader(jsonData))
		if err != nil {
			return err
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("User-Agent", userAgent)

		resp, err := bot.httpClient.Do(req)
		if err != nil {
			return err
		}
		status := resp.StatusCode
		retryAfter := parseRetryAfter(resp.Header.Get("Retry-After"))
		resp.Body.Close()

		if status == http.StatusTooManyRequests && attempt < webhookMaxAttempts {
			log.Printf("Discord rate limit (429), nouvelle tentative dans %s", retryAfter)
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(retryAfter):
			}
			continue
		}

		if status < 200 || status >= 300 {
			return fmt.Errorf("webhook returned status %d", status)
		}
		return nil
	}
}

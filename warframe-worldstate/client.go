// Package worldstate donne a chaque bot une source de repli quand
// api.warframestat.us decroche.
//
// Origine : le 2026-08-20, warframestat a servi pendant plus de deux heures un
// worldstate fige, en HTTP 200, avec un JSON parfaitement valide. Les bots
// decodaient normalement, ne trouvaient rien de neuf, et se taisaient — une
// panne indistinguable d'une soiree calme. Pendant ce temps la source amont de
// Digital Extremes, dont warframestat n'est qu'un parseur, avait 1,5 minute de
// retard.
//
// Ce module existe pour que cette connaissance vive a UN seul endroit. Le
// projet duplique deja loadEnvFile dix fois et les types Discord neuf fois ;
// ajouter une dixieme copie du format brut de Digital Extremes garantissait
// qu'un changement de schema soit corrige dans cinq fichiers sur six.
//
// Principe de conception : le module rend du JSON **a la forme de
// warframestat**, pas ses propres types. Chaque bot continue donc de decoder
// avec ses structures existantes et ses filtres inchanges — la bascule de
// source ne traverse aucune logique metier.
package worldstate

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"

	wflog "warframe-log"
)

// Kind designe le contenu voulu. Chaque valeur correspond a un endpoint de
// warframestat et a une cle du worldstate de Digital Extremes.
type Kind string

const (
	KindFissures   Kind = "fissures"
	KindInvasions  Kind = "invasions"
	KindArchonHunt Kind = "archonHunt"
	KindNews       Kind = "news"
	KindSortie     Kind = "sortie"
	KindVoidTrader Kind = "voidTrader"
)

// URL en var et non en const : les tests les redirigent vers un serveur local
// pour compter les requetes reellement emises.
var (
	// TimestampURL est le seul moyen de detecter un worldstate fige : le code
	// HTTP, la validite du JSON et meme la supervision officielle de WFCD
	// restent tous au vert pendant ce type de panne.
	TimestampURL = "https://api.warframestat.us/pc/timestamp"

	// DEWorldStateURL est la source officielle de Digital Extremes, celle que
	// WFCD parse. L'ancienne content.warframe.com/dynamic/worldState.php est
	// morte (404 au 2026-08-20).
	DEWorldStateURL = "https://api.warframe.com/cdn/worldState.php"
)

// Source decrit d'ou viennent les donnees d'un cycle.
const (
	SourceWarframestat = "warframestat"
	SourceDE           = "worldstate-de"
)

// Result porte les donnees et la facon dont on les a obtenues.
type Result struct {
	// Data est du JSON a la forme de warframestat, pret a etre decode par la
	// structure que le bot utilise deja.
	Data []byte

	Source   string
	Age      time.Duration // retard du worldstate amont a la lecture
	Degraded bool          // vrai des que la source primaire n'a pas repondu correctement
	Reason   string        // pourquoi on a bascule, vide en marche normale
}

// Client interroge les deux sources et choisit.
type Client struct {
	HTTP      *http.Client
	UserAgent string

	// StaleThreshold est le retard tolere sur warframestat avant de basculer.
	StaleThreshold time.Duration

	// ForceSource court-circuite le choix automatique ("warframestat" ou "de").
	// Sert au diagnostic, pas a la marche normale.
	ForceSource string

	// CacheDir accueille les tables de correspondance telechargees.
	CacheDir string

	// PrimaryRecheckInterval espace les verifications de la source primaire une
	// fois qu'on est passe en repli. Vaut StaleThreshold si laisse a zero.
	//
	// Motif chiffre le 2026-08-21 : warframestat n'a ete exploitable que
	// 18 minutes sur 14 heures. Le bot fissures interrogeait quand meme
	// /pc/timestamp toutes les 60 s pour obtenir 1 440 fois par jour une
	// reponse connue d'avance, puis basculait. On reverifie desormais toutes
	// les 10 minutes, et on revient sur la primaire des qu'elle repart.
	PrimaryRecheckInterval time.Duration

	mu sync.Mutex

	// primaryStaleUntil : tant que cet instant n'est pas passe, on va
	// directement au repli sans interroger la primaire.
	primaryStaleUntil time.Time

	// primaryPublished est la derniere date de publication mesuree sur la
	// primaire. On la garde pour recalculer un age exact quand on sert le
	// verdict depuis la temporisation : reutiliser la phrase telle quelle
	// afficherait « fige depuis 11 min » pendant dix minutes de plus, dans un
	// systeme dont tout l'interet est de ne pas mentir sur l'etat reel.
	primaryPublished time.Time

	tables *tables
}

// New construit un client pret a l'emploi.
func New(userAgent string, staleThreshold time.Duration) *Client {
	if staleThreshold <= 0 {
		staleThreshold = 10 * time.Minute
	}
	return &Client{
		HTTP:           &http.Client{Timeout: 30 * time.Second},
		UserAgent:      userAgent,
		StaleThreshold: staleThreshold,
		CacheDir:       ".",
	}
}

// Fetch renvoie le contenu demande, depuis warframestat tant qu'il est frais et
// depuis Digital Extremes sinon, puis publie l'etat de sante du bot.
//
// Les deux sens de repli sont couverts : si Digital Extremes tombe alors qu'on
// comptait sur lui, on revient sur warframestat. Des donnees peut-etre perimees
// valent mieux que pas de donnees — au pire elles ne produisent aucune
// nouveaute. Les deux sources muettes produisent une erreur franche, jamais une
// reponse vide qui se lirait comme « rien a signaler ».
//
// La publication de sante est faite ici, et non dans chaque bot, pour une
// raison apprise le 2026-08-21 : le watchdog a annonce « les bots ne voient
// plus les nouveaux contenus » pendant 5 h 18, alors que six notifications
// etaient parties via le repli. Il raisonnait sur l'etat des SOURCES sans
// jamais regarder ce que les bots obtenaient reellement. Desormais chaque
// recuperation laisse une trace verifiable.
func (c *Client) Fetch(ctx context.Context, kind Kind, primaryURL string) (Result, error) {
	res, err := c.fetch(ctx, kind, primaryURL)
	wflog.RecordFetch(res.Source, res.Degraded, res.Reason, err)
	return res, err
}

func (c *Client) fetch(ctx context.Context, kind Kind, primaryURL string) (Result, error) {
	switch c.ForceSource {
	case "de":
		data, published, err := c.fetchDE(ctx, kind)
		return Result{Data: data, Source: SourceDE, Age: time.Since(published), Reason: "force par -source"}, err
	case SourceWarframestat:
		data, err := c.get(ctx, primaryURL)
		return Result{Data: data, Source: SourceWarframestat, Reason: "force par -source"}, err
	}

	var age time.Duration
	reason := ""
	useFallback := false

	if skip, cachedReason := c.primaryKnownStale(); skip {
		// On sait deja que la primaire est figee et l'echeance de reverification
		// n'est pas atteinte : inutile de lui redemander une reponse connue.
		reason = cachedReason
		useFallback = true
	} else {
		published, err := c.PrimaryAge(ctx)
		if err != nil {
			// Fraicheur non mesurable : on prend le chemin dont on connait la
			// date de publication.
			reason = fmt.Sprintf("fraicheur warframestat non mesurable (%v)", err)
			useFallback = true
		} else {
			age = time.Since(published)
			if age > c.StaleThreshold {
				reason = fmt.Sprintf("worldstate WFCD fige depuis %s", RoundedAge(age))
				useFallback = true
			}
		}
		c.notePrimary(useFallback, published)
	}

	if !useFallback {
		data, err := c.get(ctx, primaryURL)
		if err == nil {
			return Result{Data: data, Source: SourceWarframestat, Age: age}, nil
		}
		reason = fmt.Sprintf("warframestat injoignable (%v)", err)
	}

	data, dePublished, deErr := c.fetchDE(ctx, kind)
	if deErr == nil {
		return Result{
			Data:     data,
			Source:   SourceDE,
			Age:      time.Since(dePublished),
			Degraded: true,
			Reason:   reason,
		}, nil
	}

	if data, err := c.get(ctx, primaryURL); err == nil {
		return Result{
			Data:     data,
			Source:   SourceWarframestat,
			Age:      age,
			Degraded: true,
			Reason:   fmt.Sprintf("%s ; repli DE indisponible (%v)", reason, deErr),
		}, nil
	}

	return Result{Source: "aucune", Degraded: true, Reason: reason},
		fmt.Errorf("les deux sources sont muettes: %s ; DE: %v", reason, deErr)
}

// primaryKnownStale dit si l'on peut sauter la verification de la source
// primaire, et rappelle pourquoi on l'avait ecartee.
func (c *Client) primaryKnownStale() (bool, string) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.primaryStaleUntil.IsZero() || time.Now().After(c.primaryStaleUntil) {
		return false, ""
	}
	if c.primaryPublished.IsZero() {
		return true, "worldstate WFCD juge fige au dernier releve"
	}
	// Age recalcule, pas recopie.
	return true, fmt.Sprintf("worldstate WFCD fige depuis %s", RoundedAge(time.Since(c.primaryPublished)))
}

// notePrimary retient le verdict pour espacer les verifications suivantes.
// Une primaire redevenue saine efface immediatement la temporisation : on
// revient dessus au cycle suivant, sans attendre l'echeance.
func (c *Client) notePrimary(stale bool, published time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if !stale {
		c.primaryStaleUntil = time.Time{}
		c.primaryPublished = time.Time{}
		return
	}

	interval := c.PrimaryRecheckInterval
	if interval <= 0 {
		interval = c.StaleThreshold
	}
	c.primaryStaleUntil = time.Now().Add(interval)
	c.primaryPublished = published
}

// PrimaryAge renvoie la date de publication du worldstate servi par
// warframestat.
func (c *Client) PrimaryAge(ctx context.Context) (time.Time, error) {
	body, err := c.get(ctx, TimestampURL)
	if err != nil {
		return time.Time{}, err
	}

	var raw string
	if err := json.Unmarshal(body, &raw); err != nil {
		return time.Time{}, fmt.Errorf("timestamp illisible: %w", err)
	}

	ts, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		return time.Time{}, fmt.Errorf("timestamp %q non conforme: %w", raw, err)
	}
	return ts.UTC(), nil
}

// fetchDE lit le worldstate brut et le traduit dans la forme de warframestat.
func (c *Client) fetchDE(ctx context.Context, kind Kind) ([]byte, time.Time, error) {
	body, err := c.get(ctx, DEWorldStateURL)
	if err != nil {
		return nil, time.Time{}, err
	}

	var raw rawWorldState
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil, time.Time{}, fmt.Errorf("worldstate DE illisible: %w", err)
	}

	published := time.Unix(raw.Time, 0).UTC()

	tables, err := c.loadTables(ctx, kind)
	if err != nil {
		return nil, published, err
	}

	data, err := convert(kind, &raw, tables)
	if err != nil {
		return nil, published, err
	}
	return data, published, nil
}

func (c *Client) get(ctx context.Context, url string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", c.UserAgent)

	resp, err := c.HTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s a renvoye %d", url, resp.StatusCode)
	}
	return io.ReadAll(resp.Body)
}

// fetchWithCache telecharge, VALIDE, puis ecrit — dans cet ordre. Le bot
// arbitrage a deja connu la panne inverse : un 200 porteur de contenu corrompu
// etait persiste, puis relu a chaque redemarrage, transformant un incident
// passager en panne definitive. Le cache relu est revalide pour la meme raison.
func (c *Client) fetchWithCache(ctx context.Context, url, name string, validate func([]byte) error) ([]byte, error) {
	path := filepath.Join(c.CacheDir, name)

	body, netErr := c.get(ctx, url)
	if netErr == nil {
		if err := validate(body); err == nil {
			if err := os.WriteFile(path, body, 0o644); err != nil {
				logf("cache %s non ecrit: %v", name, err)
			}
			return body, nil
		} else {
			netErr = fmt.Errorf("contenu rejete: %w", err)
		}
	}

	cached, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("%v (et pas de cache: %v)", netErr, err)
	}
	if err := validate(cached); err != nil {
		return nil, fmt.Errorf("%v (et cache invalide: %v)", netErr, err)
	}

	logf("%s servi depuis le cache (%v)", name, netErr)
	return cached, nil
}

// RoundedAge rend une duree lisible par un humain. Le format natif de Go
// ("2h5m0s") est illisible dans un message Discord.
func RoundedAge(d time.Duration) string {
	if d < 0 {
		d = -d
	}
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%d s", int(d.Round(time.Second).Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%d min", int(d.Round(time.Minute).Minutes()))
	default:
		d = d.Round(time.Minute)
		return fmt.Sprintf("%d h %02d", int(d.Hours()), int(d.Minutes())%60)
	}
}

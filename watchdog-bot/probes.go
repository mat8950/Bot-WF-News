package main

// Les sondes. Chacune repond a un scenario de panne precis, et chacune existe
// parce que le scenario correspondant est soit deja arrive, soit invisible par
// les moyens habituels.
//
// Principe directeur : une sonde ne doit jamais confondre « tout va bien » et
// « je n'ai pas pu regarder ». Les deux etats sont distincts et rapportes
// differemment — c'est exactement la confusion qui a rendu la panne du
// 2026-08-20 invisible pendant deux heures.

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"
)

type checkStatus int

const (
	statusOK checkStatus = iota
	statusWarn
	statusDown
)

func (s checkStatus) icon() string {
	switch s {
	case statusOK:
		return "✅"
	case statusWarn:
		return "🟠"
	default:
		return "🔴"
	}
}

func (s checkStatus) label() string {
	switch s {
	case statusOK:
		return "retabli"
	case statusWarn:
		return "degrade"
	default:
		return "en panne"
	}
}

// checkResult est le verdict d'une sonde pour un cycle.
type checkResult struct {
	ID     string
	Label  string
	Status checkStatus
	Detail string

	// Impact dit, en clair, ce que l'utilisateur perd. C'est ce qui transforme
	// une alerte technique en information actionnable.
	Impact string
}

const (
	warframestatTimestampURL = "https://api.warframestat.us/pc/timestamp"
	warframestatFissuresURL  = "https://api.warframestat.us/pc/fissures"
	deWorldStateURL          = "https://api.warframe.com/cdn/worldState.php"
	solNodesURL              = "https://raw.githubusercontent.com/WFCD/warframe-worldstate-data/master/data/solNodes.json"
	browseWFScheduleURL      = "https://browse.wf/arbys.txt"

	arbitrationCachePath = "../arbitration-bot/arbitration_schedule.txt"
)

// probeAll execute toutes les sondes et derive le verdict croise.
func (bot *WatchdogBot) probeAll(ctx context.Context) []checkResult {
	results := []checkResult{
		bot.probeClockDrift(ctx),
		bot.probeWorldstateFreshness(ctx),
		bot.probeWarframestatContent(ctx),
		bot.probeDEWorldstate(ctx),
		bot.probeArbitrationSchedule(ctx),
		bot.probeSolNodes(ctx),
		bot.probeOrchestrator(),
	}

	results = append(results, deriveBlindness(results))
	results = append(results, bot.probeWebhooks(ctx)...)

	// Derniere etape, et la plus importante : confronter les verdicts a ce que
	// les bots obtiennent reellement. Sans elle, le watchdog annonce l'etat des
	// sources en croyant annoncer l'etat du service — c'est ce qui a produit
	// « les bots ne voient plus les nouveaux contenus » pendant que six
	// notifications partaient normalement.
	delivery, health := bot.probeBotDelivery()
	results = append(results, delivery)

	return reconcileWithReality(results, health)
}

// --- Scenario 13 : horloge locale derivee -----------------------------------
//
// Placee en premier volontairement. Toute la detection de fraicheur compare une
// date distante a l'horloge locale ; si celle-ci derive, les sondes de
// fraicheur mentent dans les deux sens — soit une fausse alerte, soit, bien
// pire, une vraie panne rendue invisible.

func (bot *WatchdogBot) probeClockDrift(ctx context.Context) checkResult {
	r := checkResult{
		ID:     "clock-drift",
		Label:  "Horloge du serveur",
		Impact: "les seuils de fraicheur deviennent faux, dans un sens comme dans l'autre",
	}

	req, err := http.NewRequestWithContext(ctx, "HEAD", deWorldStateURL, nil)
	if err != nil {
		r.Status = statusWarn
		r.Detail = fmt.Sprintf("requete impossible: %v", err)
		return r
	}
	req.Header.Set("User-Agent", userAgent)

	sent := time.Now()
	resp, err := bot.httpClient.Do(req)
	if err != nil {
		// Injoignable : c'est le probleme d'une autre sonde, pas de celle-ci.
		r.Status = statusWarn
		r.Detail = "non mesurable (serveur de reference injoignable)"
		return r
	}
	defer resp.Body.Close()

	remoteRaw := resp.Header.Get("Date")
	if remoteRaw == "" {
		r.Status = statusWarn
		r.Detail = "non mesurable (pas d'en-tete Date)"
		return r
	}

	remote, err := http.ParseTime(remoteRaw)
	if err != nil {
		r.Status = statusWarn
		r.Detail = fmt.Sprintf("en-tete Date illisible: %q", remoteRaw)
		return r
	}

	// On compare au milieu de l'aller-retour pour ne pas compter la latence
	// comme de la derive.
	mid := sent.Add(time.Since(sent) / 2)
	drift := mid.Sub(remote)
	if drift < 0 {
		drift = -drift
	}

	tolerance := time.Duration(bot.config.ClockDriftToleranceSeconds) * time.Second
	if drift > tolerance {
		r.Status = statusWarn
		r.Detail = fmt.Sprintf("derive de %s (tolerance %s) — verifier NTP", roundedAge(drift), roundedAge(tolerance))
		return r
	}

	r.Status = statusOK
	r.Detail = fmt.Sprintf("derive de %s", drift.Round(time.Second))
	return r
}

// --- Scenario 1 : worldstate WFCD fige --------------------------------------
//
// La panne du 2026-08-20. HTTP 200, JSON valide, donnees vieilles de 1 h 57.

func (bot *WatchdogBot) probeWorldstateFreshness(ctx context.Context) checkResult {
	r := checkResult{
		ID:     "worldstate-freshness",
		Label:  "Fraicheur du worldstate WFCD",
		Impact: "les bots ne voient plus les nouveaux contenus, sans aucune erreur visible",
	}

	body, err := bot.httpGet(ctx, warframestatTimestampURL)
	if err != nil {
		r.Status = statusDown
		r.Detail = fmt.Sprintf("timestamp injoignable: %v", err)
		return r
	}

	var raw string
	if err := json.Unmarshal(body, &raw); err != nil {
		r.Status = statusDown
		r.Detail = fmt.Sprintf("timestamp illisible: %v", err)
		return r
	}

	published, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		r.Status = statusDown
		r.Detail = fmt.Sprintf("timestamp non conforme (%q)", raw)
		return r
	}

	age := time.Since(published)
	threshold := time.Duration(bot.config.StaleThresholdMinutes) * time.Minute

	if age > threshold {
		r.Status = statusDown
		r.Detail = fmt.Sprintf("fige depuis %s (seuil %s) — publie a %s",
			roundedAge(age), roundedAge(threshold), published.UTC().Format("15:04:05 UTC"))
		return r
	}

	r.Status = statusOK
	r.Detail = fmt.Sprintf("retard de %s", roundedAge(age))
	return r
}

// --- Scenarios 2 et 3 : warframestat injoignable ou schema change -----------

func (bot *WatchdogBot) probeWarframestatContent(ctx context.Context) checkResult {
	r := checkResult{
		ID:     "warframestat-content",
		Label:  "Contenu warframestat",
		Impact: "source primaire inutilisable, les bots basculent sur Digital Extremes",
	}

	body, err := bot.httpGet(ctx, warframestatFissuresURL)
	if err != nil {
		r.Status = statusDown
		r.Detail = err.Error()
		return r
	}

	var fissures []struct {
		ID          string `json:"id"`
		Node        string `json:"node"`
		MissionType string `json:"missionType"`
		Expiry      string `json:"expiry"`
	}
	if err := json.Unmarshal(body, &fissures); err != nil {
		r.Status = statusDown
		r.Detail = fmt.Sprintf("reponse illisible: %v", err)
		return r
	}

	if len(fissures) == 0 {
		// Il y a toujours des fissures en jeu. Une liste vide est une anomalie,
		// jamais un etat normal.
		r.Status = statusDown
		r.Detail = "aucune fissure retournee — anomalie, il y en a toujours en jeu"
		return r
	}

	// Verification de schema : un champ cle disparu se decode en zero-value
	// sans la moindre erreur. C'est ainsi que le bot archon est reste muet
	// pendant des mois quand l'API a supprime son champ `active`.
	missing := []string{}
	f := fissures[0]
	if f.ID == "" {
		missing = append(missing, "id")
	}
	if f.Node == "" {
		missing = append(missing, "node")
	}
	if f.MissionType == "" {
		missing = append(missing, "missionType")
	}
	if f.Expiry == "" {
		missing = append(missing, "expiry")
	}
	if len(missing) > 0 {
		r.Status = statusDown
		r.Detail = fmt.Sprintf("champs absents du schema: %s", strings.Join(missing, ", "))
		return r
	}

	r.Status = statusOK
	r.Detail = fmt.Sprintf("%d fissures, schema conforme", len(fissures))
	return r
}

// --- Scenarios 4 et 5 : la source de repli ----------------------------------

func (bot *WatchdogBot) probeDEWorldstate(ctx context.Context) checkResult {
	r := checkResult{
		ID:     "de-worldstate",
		Label:  "Worldstate Digital Extremes (repli)",
		Impact: "plus de filet si warframestat decroche",
	}

	body, err := bot.httpGet(ctx, deWorldStateURL)
	if err != nil {
		r.Status = statusDown
		r.Detail = err.Error()
		return r
	}

	var ws struct {
		Time           int64 `json:"Time"`
		ActiveMissions []struct {
			Node string `json:"Node"`
		} `json:"ActiveMissions"`
	}
	if err := json.Unmarshal(body, &ws); err != nil {
		r.Status = statusDown
		r.Detail = fmt.Sprintf("worldstate illisible: %v", err)
		return r
	}

	if len(ws.ActiveMissions) == 0 {
		r.Status = statusDown
		r.Detail = "ActiveMissions vide ou absent — schema change ou reponse tronquee"
		return r
	}

	age := time.Since(time.Unix(ws.Time, 0))
	threshold := time.Duration(bot.config.StaleThresholdMinutes) * time.Minute
	if age > threshold {
		r.Status = statusDown
		r.Detail = fmt.Sprintf("fige depuis %s", roundedAge(age))
		return r
	}

	r.Status = statusOK
	r.Detail = fmt.Sprintf("%d fissures, retard de %s", len(ws.ActiveMissions), roundedAge(age))
	return r
}

// --- Scenario 6 : cecite totale ---------------------------------------------
//
// Le seul verdict croise. Tant qu'une des deux sources repond, on est degrade ;
// quand les deux tombent, plus aucun bot ne voit quoi que ce soit.

func deriveBlindness(results []checkResult) checkResult {
	r := checkResult{
		ID:     "blindness",
		Label:  "Couverture des sources",
		Impact: "PLUS AUCUNE notification de contenu n'est possible",
	}

	primaryOK, fallbackOK := false, false
	for _, c := range results {
		switch c.ID {
		case "worldstate-freshness":
			primaryOK = c.Status == statusOK
		case "de-worldstate":
			fallbackOK = c.Status == statusOK
		}
	}

	switch {
	case primaryOK && fallbackOK:
		r.Status = statusOK
		r.Detail = "les deux sources repondent"
	case primaryOK || fallbackOK:
		r.Status = statusOK // degradation deja signalee par la sonde concernee
		r.Detail = "une source sur deux, le repli couvre"
	default:
		r.Status = statusDown
		r.Detail = "warframestat ET Digital Extremes sont hors service"
	}
	return r
}

// --- Scenarios 7 et 8 : planning des arbitrages -----------------------------

func (bot *WatchdogBot) probeArbitrationSchedule(ctx context.Context) checkResult {
	r := checkResult{
		ID:     "arbitration-schedule",
		Label:  "Planning des arbitrages",
		Impact: "plus d'annonce d'arbitrage a l'expiration du cache",
	}

	// Joignabilite en HEAD : le fichier pese ~961 Ko, le telecharger a chaque
	// cycle couterait 28 Mo par heure pour une information binaire.
	reachable := true
	reachErr := ""
	if req, err := http.NewRequestWithContext(ctx, "HEAD", browseWFScheduleURL, nil); err == nil {
		req.Header.Set("User-Agent", userAgent)
		resp, err := bot.httpClient.Do(req)
		if err != nil {
			reachable, reachErr = false, err.Error()
		} else {
			defer resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				reachable, reachErr = false, fmt.Sprintf("statut %d", resp.StatusCode)
			}
		}
	}

	// Couverture du cache local : c'est lui qui fait tourner le bot quand
	// browse.wf est absent, donc c'est lui qui compte vraiment.
	covered, until, cacheErr := scheduleCoverage(arbitrationCachePath, time.Now())

	switch {
	case !covered && !reachable:
		r.Status = statusDown
		r.Detail = fmt.Sprintf("browse.wf injoignable (%s) et cache inutilisable (%v)", reachErr, cacheErr)
	case !covered:
		r.Status = statusWarn
		r.Detail = fmt.Sprintf("cache local sans creneau courant (%v)", cacheErr)
	case !reachable:
		r.Status = statusWarn
		r.Detail = fmt.Sprintf("browse.wf injoignable (%s), cache valable jusqu'au %s",
			reachErr, until.UTC().Format("2006-01-02"))
	default:
		r.Status = statusOK
		r.Detail = fmt.Sprintf("planning couvert jusqu'au %s", until.UTC().Format("2006-01-02"))
	}
	return r
}

// scheduleCoverage lit le cache du planning et dit s'il couvre encore l'instant
// donne. Format : `<unix_ts>,<NodeKey>` par ligne.
func scheduleCoverage(path string, now time.Time) (bool, time.Time, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return false, time.Time{}, err
	}

	var last int64
	lines := strings.Split(string(data), "\n")
	for i := len(lines) - 1; i >= 0 && last == 0; i-- {
		line := strings.TrimSpace(lines[i])
		if line == "" {
			continue
		}
		parts := strings.SplitN(line, ",", 2)
		if ts, err := strconv.ParseInt(parts[0], 10, 64); err == nil {
			last = ts
		}
	}

	if last == 0 {
		return false, time.Time{}, fmt.Errorf("aucun horodatage exploitable dans %s", path)
	}

	until := time.Unix(last, 0)
	return until.After(now), until, nil
}

// --- Scenario 9 : table des nodes -------------------------------------------

func (bot *WatchdogBot) probeSolNodes(ctx context.Context) checkResult {
	r := checkResult{
		ID:     "sol-nodes",
		Label:  "Table des nodes (WFCD)",
		Impact: "noms de nodes irresolvables sur le chemin de repli",
	}

	req, err := http.NewRequestWithContext(ctx, "HEAD", solNodesURL, nil)
	if err != nil {
		r.Status = statusWarn
		r.Detail = err.Error()
		return r
	}
	req.Header.Set("User-Agent", userAgent)

	resp, err := bot.httpClient.Do(req)
	if err != nil {
		r.Status = statusWarn
		r.Detail = fmt.Sprintf("injoignable: %v (les bots ont un cache disque)", err)
		return r
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		r.Status = statusWarn
		r.Detail = fmt.Sprintf("statut %d (les bots ont un cache disque)", resp.StatusCode)
		return r
	}

	r.Status = statusOK
	r.Detail = "disponible"
	return r
}

// --- Scenarios 11 et 12 : sante des bots ------------------------------------
//
// L'orchestrateur publie son etat dans un fichier ; le watchdog le lit. Un
// fichier, pas un port ni un signal : ca survit a un redemarrage de l'un ou de
// l'autre et ca n'ajoute aucun couplage entre les deux processus.

type orchestratorStatus struct {
	Updated string `json:"updated"`
	Bots    []struct {
		Name     string `json:"name"`
		Enabled  bool   `json:"enabled"`
		Running  bool   `json:"running"`
		Restarts int    `json:"restarts"`
		LastErr  string `json:"last_error"`
	} `json:"bots"`
}

func (bot *WatchdogBot) probeOrchestrator() checkResult {
	r := checkResult{
		ID:     "orchestrator",
		Label:  "Orchestrateur et bots",
		Impact: "un bot arrete ne notifie plus rien de son domaine",
	}

	path := bot.config.OrchestratorStatusPath
	if path == "" {
		r.Status = statusOK
		r.Detail = "sonde desactivee"
		return r
	}

	data, err := os.ReadFile(path)
	if err != nil {
		r.Status = statusWarn
		r.Detail = fmt.Sprintf("etat illisible (%v) — orchestrateur trop ancien pour le publier ?", err)
		return r
	}

	var st orchestratorStatus
	if err := json.Unmarshal(data, &st); err != nil {
		r.Status = statusWarn
		r.Detail = fmt.Sprintf("etat illisible: %v", err)
		return r
	}

	updated, err := time.Parse(time.RFC3339, st.Updated)
	if err != nil {
		r.Status = statusWarn
		r.Detail = fmt.Sprintf("horodatage d'etat illisible: %q", st.Updated)
		return r
	}

	// Scenario 12 : l'orchestrateur ne publie plus. Il est mort ou bloque, et
	// personne ne relance les bots qui tombent.
	maxAge := time.Duration(bot.config.OrchestratorStatusMaxAgeSeconds) * time.Second
	if age := time.Since(updated); age > maxAge {
		r.Status = statusDown
		r.Detail = fmt.Sprintf("l'orchestrateur n'a rien publie depuis %s — processus mort ou bloque", roundedAge(age))
		return r
	}

	// Scenario 11 : un bot active mais arrete.
	var stopped, flapping []string
	for _, b := range st.Bots {
		if !b.Enabled {
			continue
		}
		if !b.Running {
			detail := b.Name
			if b.LastErr != "" {
				detail += " (" + b.LastErr + ")"
			}
			stopped = append(stopped, detail)
		}
		if b.Restarts >= 3 {
			flapping = append(flapping, fmt.Sprintf("%s (%d redemarrages)", b.Name, b.Restarts))
		}
	}
	sort.Strings(stopped)
	sort.Strings(flapping)

	switch {
	case len(stopped) > 0:
		r.Status = statusDown
		r.Detail = "bots arretes: " + strings.Join(stopped, ", ")
	case len(flapping) > 0:
		r.Status = statusWarn
		r.Detail = "crash-loop: " + strings.Join(flapping, ", ")
	default:
		r.Status = statusOK
		r.Detail = fmt.Sprintf("%d bots surveilles, tous vivants", len(st.Bots))
	}
	return r
}

// --- Scenario 10 : webhooks Discord revoques --------------------------------
//
// Un webhook supprime cote Discord rend un canal definitivement muet, sans
// aucune trace ailleurs que dans les logs du bot concerne. Un GET sur l'URL
// renvoie ses metadonnees et suffit a le detecter.

func (bot *WatchdogBot) probeWebhooks(ctx context.Context) []checkResult {
	var results []checkResult

	for _, w := range collectWebhooks() {
		r := checkResult{
			ID:     "webhook-" + w.Name,
			Label:  "Webhook " + w.Name,
			Impact: "ce salon ne recoit plus rien",
		}

		status, err := bot.webhookStatus(ctx, w.URL)
		switch {
		case err != nil:
			r.Status = statusWarn
			r.Detail = fmt.Sprintf("non verifiable: %v", err)
		case status == http.StatusOK:
			r.Status = statusOK
			r.Detail = "valide"
		case status == http.StatusUnauthorized || status == http.StatusNotFound:
			r.Status = statusDown
			r.Detail = fmt.Sprintf("revoque ou supprime (statut %d)", status)
		case status == http.StatusTooManyRequests:
			r.Status = statusWarn
			r.Detail = "limite de debit Discord atteinte"
		default:
			r.Status = statusWarn
			r.Detail = fmt.Sprintf("statut inattendu %d", status)
		}

		results = append(results, r)
	}

	return results
}

func (bot *WatchdogBot) webhookStatus(ctx context.Context, url string) (int, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return 0, err
	}
	req.Header.Set("User-Agent", userAgent)

	resp, err := bot.httpClient.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	io.Copy(io.Discard, resp.Body)

	return resp.StatusCode, nil
}

const userAgent = "Warframe-Watchdog-Bot/1.0"

func (bot *WatchdogBot) httpGet(ctx context.Context, url string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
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
		return nil, fmt.Errorf("statut %d", resp.StatusCode)
	}
	return io.ReadAll(resp.Body)
}

// roundedAge rend une duree lisible par un humain dans un message Discord.
// Le format natif de Go ("2h5m0s") est illisible pour un lecteur presse.
func roundedAge(d time.Duration) string {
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

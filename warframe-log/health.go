package wflog

// Sante par bot, publiee en fichier.
//
// Motif, constate le 2026-08-21 : le watchdog a annonce « les bots ne voient
// plus les nouveaux contenus » pendant 5 h 18, alors que six notifications sont
// parties normalement via le repli Digital Extremes. Le systeme fonctionnait,
// c'est son rapport qui mentait — parce que le watchdog raisonnait sur l'etat
// des SOURCES sans jamais regarder ce que les bots faisaient reellement.
//
// Chaque bot publie donc son propre etat, et le watchdog confronte ses
// conclusions a ces faits avant d'alerter. Un fichier par bot, dans un dossier
// commun : aucun couplage entre processus, et l'age du fichier suffit a
// reperer un bot qui ne tourne plus.

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// Health est l'etat qu'un bot publie apres chaque cycle.
type Health struct {
	Bot     string `json:"bot"`
	Updated string `json:"updated"`

	// Source reellement utilisee au dernier cycle et pourquoi.
	Source   string `json:"source,omitempty"`
	Degraded bool   `json:"degraded"`
	Reason   string `json:"reason,omitempty"`

	LastSuccess string `json:"last_success,omitempty"`
	LastError   string `json:"last_error,omitempty"`
	LastErrorID string `json:"last_error_id,omitempty"`

	// ConsecutiveFailures distingue un hoquet d'une panne installee.
	ConsecutiveFailures int `json:"consecutive_failures"`

	// Deliveries compte les notifications reellement parties depuis le
	// demarrage. C'est le seul chiffre qui prouve qu'un bot fait son travail.
	Deliveries int `json:"deliveries"`
}

var health = struct {
	mu      sync.Mutex
	current Health
}{}

// RecordFetch note le resultat d'une recuperation de donnees et republie
// l'etat. Appele par le module worldstate, donc automatique pour tous les bots
// qui l'utilisent.
func RecordFetch(source string, degraded bool, reason string, err error) {
	l := current()
	if l == nil {
		return
	}

	health.mu.Lock()
	h := &health.current
	h.Bot = l.bot
	h.Source = source
	h.Degraded = degraded
	h.Reason = reason

	if err != nil {
		h.ConsecutiveFailures++
		h.LastError = err.Error()
		h.LastErrorID = l.Error("fetch", err, map[string]any{
			"source":               source,
			"consecutive_failures": h.ConsecutiveFailures,
		})
	} else {
		h.ConsecutiveFailures = 0
		h.LastSuccess = time.Now().UTC().Format(time.RFC3339)
	}
	snapshot := *h
	health.mu.Unlock()

	l.publishHealth(snapshot)
}

// RecordDelivery incremente le compteur de notifications livrees.
func RecordDelivery(n int) {
	l := current()
	if l == nil || n <= 0 {
		return
	}

	health.mu.Lock()
	health.current.Bot = l.bot
	health.current.Deliveries += n
	snapshot := health.current
	health.mu.Unlock()

	Event("delivery", map[string]any{"count": n, "total": snapshot.Deliveries})
	l.publishHealth(snapshot)
}

func (l *Logger) publishHealth(h Health) {
	dir := healthDir()
	if dir == "" {
		return
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return
	}

	h.Updated = time.Now().UTC().Format(time.RFC3339)

	data, err := json.MarshalIndent(h, "", "  ")
	if err != nil {
		return
	}

	// Ecriture atomique : le watchdog lit ces fichiers en continu et ne doit
	// jamais tomber sur un JSON a moitie ecrit, qu'il rapporterait comme une
	// panne du bot.
	path := filepath.Join(dir, "health-"+h.Bot+".json")
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
	}
}

// healthDir place les etats de sante a cote des journaux : un seul dossier
// partage, que l'orchestrateur transmet par WF_LOG_DIR.
func healthDir() string {
	if d := os.Getenv("WF_HEALTH_DIR"); d != "" {
		return d
	}
	return Dir()
}

// ReadHealth relit les etats publies par tous les bots. Utilise par le
// watchdog pour confronter ses conclusions aux faits.
func ReadHealth(dir string) (map[string]Health, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}

	out := map[string]Health{}
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || len(name) < 13 || name[:7] != "health-" || filepath.Ext(name) != ".json" {
			continue
		}

		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			continue
		}
		var h Health
		if err := json.Unmarshal(data, &h); err != nil || h.Bot == "" {
			continue
		}
		out[h.Bot] = h
	}
	return out, nil
}

// Age renvoie l'anciennete de la publication, et si elle est exploitable.
func (h Health) Age() (time.Duration, bool) {
	t, err := time.Parse(time.RFC3339, h.Updated)
	if err != nil {
		return 0, false
	}
	return time.Since(t), true
}

// Verdict resume l'etat d'un bot en trois valeurs, parce que deux ne suffisent
// pas : « je n'ai pas de preuve » n'est ni « il marche » ni « il est casse ».
//
// Confondre les deux a coute 7 fausses alertes le 2026-08-21, une par heure.
// Le bot arbitrage a sa propre source (browse.wf) et n'appelle donc jamais
// RecordFetch ; il publiait quand meme un etat de sante via RecordDelivery. Sans
// LastSuccess, il etait declare « sans donnees » — autrement dit, **livrer une
// notification le faisait passer pour mort**.
type Verdict int

const (
	// VerdictUnknown : aucune preuve dans un sens ni dans l'autre. Ne doit
	// jamais etre compte comme une panne, ni comme un succes.
	VerdictUnknown Verdict = iota
	VerdictWorking
	VerdictFailing
)

// Assess rend le verdict sur les faits publies, sans rien deduire.
func (h Health) Assess() Verdict {
	if h.ConsecutiveFailures > 0 {
		return VerdictFailing
	}
	// Une recuperation reussie ou une notification livree prouvent l'une comme
	// l'autre que le bot fait son travail.
	if h.LastSuccess != "" || h.Deliveries > 0 {
		return VerdictWorking
	}
	return VerdictUnknown
}

// Working reste disponible pour les usages simples, mais Assess est preferable :
// il distingue l'absence de preuve d'une preuve d'absence.
func (h Health) Working() bool {
	return h.Assess() == VerdictWorking
}

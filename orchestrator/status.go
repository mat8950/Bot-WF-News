package main

// Publication de l'etat de supervision.
//
// L'orchestrateur est le seul a savoir quels bots tournent, lesquels sont morts
// et lesquels redemarrent en boucle. Cette information ne sortait nulle part :
// elle vivait dans l'affichage terminal, que personne ne regarde sur un VPS, et
// dans les logs systemd, qu'il faut penser a consulter.
//
// Il ecrit donc un petit fichier d'etat que le watchdog relit. Un fichier, pas
// un port ni un signal : aucun couplage entre les deux processus, chacun peut
// redemarrer sans l'autre, et l'age du fichier suffit a detecter un
// orchestrateur mort — le seul cas que l'orchestrateur ne peut pas signaler
// lui-meme.

import (
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"time"
)

const statusFileName = "orchestrator-status.json"

type botStatus struct {
	Name     string `json:"name"`
	Enabled  bool   `json:"enabled"`
	Running  bool   `json:"running"`
	Restarts int    `json:"restarts"`
	LastErr  string `json:"last_error,omitempty"`
}

type supervisionStatus struct {
	Updated string      `json:"updated"`
	PID     int         `json:"pid"`
	Bots    []botStatus `json:"bots"`
}

// statusPath is the single status file, next to the shared config.json.
func (o *Orchestrator) statusPath() string {
	path := filepath.Join(o.config.BinaryPath, statusFileName)
	if abs, err := filepath.Abs(path); err == nil {
		return abs
	}
	return path
}

// publishStatus writes the current view of every bot. Called on every monitor
// tick, so the file's own age tells the watchdog whether the orchestrator is
// still alive.
func (o *Orchestrator) publishStatus() {
	status := supervisionStatus{
		Updated: time.Now().UTC().Format(time.RFC3339),
		PID:     os.Getpid(),
	}

	o.mu.RLock()
	for _, spec := range botSpecs {
		entry := botStatus{
			Name:    spec.Key,
			Enabled: spec.Enabled(o.config),
		}
		if process, ok := o.processes[spec.Key]; ok {
			entry.Running = process.Running
		}
		if state, ok := o.restarts[spec.Key]; ok {
			entry.Restarts = state.failures
			if state.failures > 0 && !entry.Running {
				entry.LastErr = fmt.Sprintf("%d echec(s) de demarrage", state.failures)
			}
		}
		status.Bots = append(status.Bots, entry)
	}
	o.mu.RUnlock()

	data, err := json.MarshalIndent(status, "", "  ")
	if err != nil {
		log.Printf("Warning: status not serialisable: %v", err)
		return
	}

	// Ecriture atomique : le watchdog lit ce fichier en continu et ne doit
	// jamais tomber sur un JSON a moitie ecrit, ce qu'il rapporterait comme une
	// panne de l'orchestrateur.
	path := o.statusPath()
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		log.Printf("Warning: status not written: %v", err)
		return
	}
	if err := os.Rename(tmp, path); err != nil {
		log.Printf("Warning: status not published: %v", err)
		os.Remove(tmp)
	}
}

// logDir est le dossier de journal partage, a la racine du deploiement, a cote
// du config.json. Transmis aux bots par WF_LOG_DIR.
func (o *Orchestrator) logDir() string {
	path := filepath.Join(o.config.BinaryPath, "logs")
	if abs, err := filepath.Abs(path); err == nil {
		return abs
	}
	return path
}

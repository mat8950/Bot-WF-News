package main

// Adaptateur vers le module partage warframe-worldstate.
//
// Quand api.warframestat.us sert un worldstate fige — ce qui est arrive le
// 2026-08-20 pendant plus de trois heures, en HTTP 200 avec un JSON valide — le
// module bascule sur la source officielle de Digital Extremes et rend le meme
// JSON. Les structures et les filtres de ce bot restent donc inchanges.

import (
	"context"
	"encoding/json"
	"log"
	"sync"
	"time"

	worldstate "warframe-worldstate"
)

// wsSource porte le client et la derniere source connue. Le mutex protege le
// cas ou un futur appel concurrent viendrait s'y ajouter : ce projet a deja
// paye une course de donnees sur un etat partage suppose mono-goroutine.
type wsSource struct {
	mu     sync.Mutex
	client *worldstate.Client
	last   string
}

var ws wsSource

// wsFetch recupere le contenu demande et le decode dans out.
func wsFetch(ctx context.Context, kind worldstate.Kind, primaryURL string, out any) error {
	ws.mu.Lock()
	if ws.client == nil {
		ws.client = worldstate.New("Warframe-VoidTrader-Bot/1.0", 10*time.Minute)
	}
	client := ws.client
	ws.mu.Unlock()

	res, err := client.Fetch(ctx, kind, primaryURL)
	if err != nil {
		return err
	}

	// Un changement de source est logue une fois, pas a chaque cycle.
	ws.mu.Lock()
	if res.Source != ws.last {
		if res.Degraded {
			log.Printf("🔀 Source basculee sur %s (retard %s) — %s",
				res.Source, worldstate.RoundedAge(res.Age), res.Reason)
		} else {
			log.Printf("✅ Source %s (retard %s)", res.Source, worldstate.RoundedAge(res.Age))
		}
		ws.last = res.Source
	}
	ws.mu.Unlock()

	return json.Unmarshal(res.Data, out)
}

package main

// Adaptateur vers le module partage warframe-worldstate.
//
// Toute la connaissance du format brut de Digital Extremes vit desormais dans
// ce module, partage par tous les bots. Ce fichier ne fait que relier la
// configuration du bot au client et journaliser les changements de source.

import (
	"context"
	"encoding/json"
	"log"
	"time"

	worldstate "warframe-worldstate"
)

func (bot *FissuresBot) worldstateClient() *worldstate.Client {
	if bot.ws == nil {
		bot.ws = worldstate.New("Warframe-Fissures-Bot/1.0",
			time.Duration(bot.config.StaleThresholdMinutes)*time.Minute)
		bot.ws.ForceSource = bot.forceSource
		bot.ws.PrimaryRecheckInterval = time.Duration(bot.config.PrimaryRecheckMinutes) * time.Minute
	}
	return bot.ws
}

// fetchFissures choisit la source puis renvoie les fissures. Le module rend du
// JSON a la forme de warframestat, donc la structure Fissure et les filtres du
// bot restent inchanges : la bascule ne traverse aucune logique metier.
func (bot *FissuresBot) fetchFissures(ctx context.Context) ([]Fissure, worldstate.Result, error) {
	res, err := bot.worldstateClient().Fetch(ctx, worldstate.KindFissures, warframeAPIURL)
	if err != nil {
		return nil, res, err
	}

	var fissures []Fissure
	if err := decodeJSON(res.Data, &fissures); err != nil {
		return nil, res, err
	}

	// Les fissures a moins d'une minute sont ecartees: le temps d'ecrire dans
	// Discord, elles seraient deja terminees.
	kept := make([]Fissure, 0, len(fissures))
	for _, f := range fissures {
		// warframestat ne connait pas encore les nodes Tau (Fornax, Perita) :
		// sans cette correction ils arrivent en « TauNode104 » / « Convoy_defense »
		// et ne matchent aucun filtre.
		f.Node, f.MissionType = worldstate.CanonicalFissure(f.Node, f.MissionType)
		if !bot.isExpiringSoon(f.Expiry) {
			kept = append(kept, f)
		}
	}
	return kept, res, nil
}

// noteSource journalise un changement de source une seule fois. La panne du
// 2026-08-20 a dure plus de deux heures: a 60 s de periode, une ligne par cycle
// aurait produit plus de cent lignes identiques.
func (bot *FissuresBot) noteSource(res worldstate.Result) {
	if res.Source == bot.lastSource {
		return
	}
	if res.Degraded {
		log.Printf("🔀 Source basculee sur %s (retard %s) — %s",
			res.Source, worldstate.RoundedAge(res.Age), res.Reason)
	} else {
		log.Printf("✅ Source %s (retard %s)", res.Source, worldstate.RoundedAge(res.Age))
	}
	bot.lastSource = res.Source
}

// decodeJSON isole le decodage pour que fetchFissures reste lisible.
func decodeJSON(data []byte, v any) error {
	return json.Unmarshal(data, v)
}

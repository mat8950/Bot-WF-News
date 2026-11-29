package main

// Validation de la configuration au demarrage.
//
// Motif : `Olympus (Olympus)` est reste dans watched_nodes sans jamais matcher
// quoi que ce soit — le vrai node s'appelle `Olympus (Mars)`. Une entree qui ne
// matchera jamais ne produit aucune erreur, aucun log, aucun symptome : elle
// fait simplement moins de notifications que prevu, ce qui est indetectable a
// l'oeil. On confronte donc la config aux tables de reference au demarrage.
//
// Volontairement non bloquant : une table indisponible ne doit pas empecher le
// bot de tourner, et un node absent de solNodes peut etre un node trop recent
// pour la table. On previent, on ne decide pas a la place de l'utilisateur.

import (
	"context"
	"fmt"
	"log"
	"sort"
	"strings"

	worldstate "warframe-worldstate"
)

// validateWatchedConfig confronte watched_nodes et watched_mission_types aux
// tables officielles et signale ce qui ne pourra jamais matcher.
func (bot *FissuresBot) validateWatchedConfig(ctx context.Context) {
	nodes, err := bot.worldstateClient().Nodes(ctx)
	if err != nil {
		log.Printf("⚠️  config non verifiee (table des nodes indisponible): %v", err)
		return
	}

	var problems []string

	// 1. Nodes surveilles qui n'existent dans aucune entree de la table.
	//    Le filtre du bot travaille en sous-chaine, on verifie donc pareil.
	for _, watched := range bot.config.WatchedNodes {
		found := false
		for _, n := range nodes {
			if n.Value != "" && strings.Contains(n.Value, watched) {
				found = true
				break
			}
		}
		if !found {
			problems = append(problems, fmt.Sprintf(
				"watched_nodes: %q ne correspond a aucun node connu%s",
				watched, suggestNode(watched, nodes)))
		}
	}

	// 2. Types de mission absents du vocabulaire de l'API. Le filtre est en
	//    egalite stricte : « Defense » ne captera jamais « Dark Sector Defense »
	//    ni « Mobile Defense », et c'est voulu — ce sont des missions
	//    differentes.
	if types, err := bot.worldstateClient().MissionTypes(ctx); err == nil {
		known := make(map[string]bool, len(types))
		for _, name := range types {
			if name != "" {
				known[name] = true
			}
		}
		for _, watched := range bot.config.WatchedMissionTypes {
			if !known[watched] {
				problems = append(problems, fmt.Sprintf(
					"watched_mission_types: %q n'est pas un type connu de l'API", watched))
			}
		}

		// 3. Node surveille dont le type habituel n'est dans aucun type
		//    surveille : combinaison legale mais probablement involontaire.
		if len(bot.config.WatchedMissionTypes) > 0 {
			watchedTypes := make(map[string]bool, len(bot.config.WatchedMissionTypes))
			for _, t := range bot.config.WatchedMissionTypes {
				watchedTypes[t] = true
			}
			for _, watched := range bot.config.WatchedNodes {
				for _, n := range nodes {
					if n.Value == "" || !strings.Contains(n.Value, watched) {
						continue
					}
					if n.Type != "" && !watchedTypes[n.Type] {
						problems = append(problems, fmt.Sprintf(
							"%s est de type %q, absent de watched_mission_types — ce node ne notifiera que si l'API annonce un autre type",
							n.Value, n.Type))
					}
					break
				}
			}
		}
	}

	if len(problems) == 0 {
		log.Printf("✅ config verifiee: %d nodes et %d types surveilles, tous valides",
			len(bot.config.WatchedNodes), len(bot.config.WatchedMissionTypes))
		return
	}

	log.Printf("⚠️  %d probleme(s) de configuration — ces entrees ne notifieront rien:", len(problems))
	for _, p := range problems {
		log.Printf("   • %s", p)
	}
}

// suggestNode propose le node le plus proche quand un nom ne matche pas, en
// comparant la partie avant la parenthese. « Olympus (Olympus) » retrouve ainsi
// « Olympus (Mars) », qui etait la faute reelle.
func suggestNode(watched string, nodes map[string]worldstate.Node) string {
	base := strings.TrimSpace(strings.Split(watched, "(")[0])
	if base == "" {
		return ""
	}

	var matches []string
	for _, n := range nodes {
		if n.Value == "" {
			continue
		}
		if strings.EqualFold(strings.TrimSpace(strings.Split(n.Value, "(")[0]), base) {
			matches = append(matches, n.Value)
		}
	}
	if len(matches) == 0 {
		return ""
	}

	sort.Strings(matches)
	return fmt.Sprintf(" (vouliez-vous dire %s ?)", strings.Join(matches, ", "))
}

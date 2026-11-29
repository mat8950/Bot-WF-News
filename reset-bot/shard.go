package main

// Eclat d'Archonte hebdomadaire de Bird 3 (Cavia).
//
// Le wiki le decrit ainsi : « One normal Crimson, Amber, and Azure Archon Shard
// that rotates its color weekly can be purchased from Bird 3 of Cavia for
// 30,000, requiring players to be at Rank 5 - Illuminate to purchase. »
//
// **Cette rotation n'est publiee nulle part.** Recherche exhaustive du
// 2026-08-22 : aucun des six endpoints marchands de warframestat, aucune cle du
// worldstate de Digital Extremes (`Cavia` et `Bird` : zero occurrence), aucune
// des 44 016 entrees des tables de butin, ni `archonShards.json` ni
// `syndicatesData.json`. L'API expose les *missions* des syndicats, jamais leur
// *boutique* — ni Bird 3, ni Ticker, ni Nakak.
//
// Elle est donc **calculee**, comme WFCD calcule l'offre de Teshin qui n'est pas
// publiee non plus : un ancrage observe en jeu, puis de l'arithmetique sur le
// compteur de semaine que le bot lit deja dans l'initiative de clan.
//
// Consequence assumee : si l'ordre du cycle ou l'ancrage est faux, le bot se
// trompera chaque semaine sans que rien ne le detecte. D'ou trois garde-fous —
// les deux valeurs sont **dans la configuration** et non dans le code, le rendu
// affiche le numero de semaine pour qu'un decalage se repere a l'oeil, et le
// message dit explicitement « calculee ».
//
// Ancrage initial : semaine 653, Crimson, observe en jeu le 2026-08-22.

import (
	"fmt"
	"strings"
)

// ShardRotation decrit le cycle observe. Non configuree = section absente.
type ShardRotation struct {
	AnchorWeek  int    `json:"anchor_week"`
	AnchorColor string `json:"anchor_color"`

	// Cycle est l'ordre suppose de la rotation. C'est une hypothese, pas une
	// donnee : le wiki enumere les trois couleurs sans preciser leur ordre.
	Cycle []string `json:"cycle"`

	Cost string `json:"cost"`
	Rank string `json:"rank"`
}

func (r ShardRotation) configured() bool {
	return r.AnchorWeek > 0 && r.AnchorColor != "" && len(r.Cycle) > 0
}

// colorFor rend la couleur attendue pour une semaine donnee.
//
// Rend une erreur plutot qu'une couleur approximative quand la configuration est
// incoherente : une section absente ne ment pas, une section fausse si.
func (r ShardRotation) colorFor(week int) (string, error) {
	if !r.configured() {
		return "", fmt.Errorf("rotation non configuree")
	}
	if week <= 0 {
		return "", fmt.Errorf("numero de semaine inconnu")
	}

	start := -1
	for i, c := range r.Cycle {
		if strings.EqualFold(c, r.AnchorColor) {
			start = i
			break
		}
	}
	if start < 0 {
		return "", fmt.Errorf("couleur d'ancrage %q absente du cycle %v", r.AnchorColor, r.Cycle)
	}

	// Double modulo : en Go, -1 % 3 vaut -1, ce qui indexerait hors du tableau
	// pour une semaine anterieure a l'ancrage.
	n := len(r.Cycle)
	return r.Cycle[((week-r.AnchorWeek+start)%n+n)%n], nil
}

// shardEmoji donne un reperage visuel sans dependre d'un emoji personnalise du
// serveur, qui ne s'afficherait pas partout.
func shardEmoji(color string) string {
	switch strings.ToLower(color) {
	case "crimson":
		return "🔴"
	case "amber":
		return "🟡"
	case "azure":
		return "🔵"
	case "topaz":
		return "🟠"
	case "violet":
		return "🟣"
	case "emerald":
		return "🟢"
	}
	return "⚪"
}

// bossShard donne l'eclat rapporte par la chasse aux Archontes en cours.
// Correspondance fixe et documentee par le wiki, deja utilisee par le bot
// archon pour choisir son avatar : Amar -> Crimson, Nira -> Amber,
// Boreal -> Azure.
//
// L'API renvoie « Archon Amar » et non « Amar » — changement de forme qui avait
// deja casse trois choses dans le bot archon en aout 2026. On compare donc en
// sous-chaine plutot qu'en egalite.
func bossShard(boss string) string {
	b := strings.ToLower(boss)
	switch {
	case strings.Contains(b, "amar"):
		return "Crimson"
	case strings.Contains(b, "nira"):
		return "Amber"
	case strings.Contains(b, "boreal"):
		return "Azure"
	}
	return ""
}

// renderShards compose la section des eclats d'Archonte.
//
// Elle melange trois natures d'information, et le rendu doit permettre de les
// distinguer :
//
//   - **mesure** : la chasse de la semaine, lue dans l'API ;
//   - **calcul** : la couleur chez Bird 3, faute de source (voir en-tete) ;
//   - **reference** : les taux de butin, statiques, releves dans les tables
//     WFCD le 2026-08-22 et figes ici pour ne pas telecharger 4,4 Mo chaque
//     semaine pour des valeurs qui ne bougent pas.
//
// Les taux de reference ne changent pas, mais ils sont attaches a des missions
// qui changent : c'est ce qui repond a « est-ce que ca vaut le coup cette
// semaine ? ».
func (bot *ResetBot) renderShards(week int, boss string) string {
	hunt := bossShard(boss)
	bird, birdErr := bot.config.ShardRotation.colorFor(week)

	// Aucune des deux informations vivantes : la section n'a plus rien
	// d'hebdomadaire, on la retire plutot que d'afficher un memo fige.
	if hunt == "" && birdErr != nil {
		return ""
	}

	var b strings.Builder
	b.WriteString("\n**Éclats d'Archonte cette semaine**\n")

	if hunt != "" {
		fmt.Fprintf(&b, "%s Chasse aux Archontes — **%s** · 80 %% normal, 20 %% Tauforgé (≈39,8 %% effectif)\n",
			shardEmoji(hunt), hunt)
	}

	if birdErr == nil {
		cost, rank := bot.config.ShardRotation.Cost, bot.config.ShardRotation.Rank
		if cost == "" {
			cost = "30 000"
		}
		if rank == "" {
			rank = "rang 5 — Illuminate"
		}
		fmt.Fprintf(&b, "%s Bird 3 (Cavia) — **%s** · `%s` · %s\n", shardEmoji(bird), bird, cost, rank)
		fmt.Fprintf(&b, "_Rotation Bird 3 calculée (semaine %d), non publiée par l'API._\n", week)
	}

	// Taux releves dans drops.warframestat.us/data/all.slim.json le 2026-08-22.
	// Figes volontairement : la table est statique et pese 4,4 Mo pour des
	// valeurs qui ne bougent pas.
	b.WriteString("\n_Autres sources :_\n")
	b.WriteString("· **Temporal Archimedea** — seule source des coalescents (Topaz, Violet, Emerald) et des Tauforgés · 15,3 % argent · 7,5 % or · 9,1 % Tau légendaire\n")
	b.WriteString("· **Deep Archimedea** — 17,5 % argent · 13,1 % or · 16,7 % Tau légendaire\n")
	b.WriteString("· **Netracells** — 17,5 % normal · 4,2 % Tauforgé\n")
	b.WriteString("· **The Descendia** (Steel Path, après Infernum 21) — 7,5 %, normaux uniquement\n")
	b.WriteString("· **Calendrier 1999** — normaux et coalescents, selon défis\n")
	b.WriteString("· **Fusion coalescente** — 2 éclats normaux → 1 Topaz / Violet / Emerald\n")

	return b.String()
}

package main

// Verification des remontees d'etat.
//
// Motif exact, constate le 2026-08-21 : le watchdog a annonce
//
//	« 🔴 Fraicheur du worldstate WFCD — Consequence : les bots ne voient plus
//	  les nouveaux contenus, sans aucune erreur visible. »
//
// pendant 5 h 18. Or les journaux montrent que six notifications sont parties
// normalement pendant cette fenetre, via le repli Digital Extremes. Le systeme
// fonctionnait ; c'est son rapport qui mentait.
//
// La cause est structurelle : le watchdog raisonnait sur l'etat des SOURCES et
// en deduisait l'etat des BOTS, sans jamais verifier. Un moniteur qui deduit au
// lieu de mesurer finit par decrire un monde qui n'existe plus — ici, celui
// d'avant le repli automatique.
//
// Ce fichier ajoute la mesure manquante : chaque bot publie ce qu'il obtient
// reellement, et le watchdog confronte ses conclusions a ces faits avant
// d'alerter.

import (
	"fmt"
	"sort"
	"strings"
	"time"

	wflog "warframe-log"
)

// healthMaxAge : au-dela, l'etat publie par un bot n'est plus une preuve de
// bonne sante, seulement une trace ancienne. Genereux volontairement — le bot
// archon ne verifie qu'une fois par jour.
const healthMaxAge = 30 * time.Minute

// probeBotDelivery lit les etats publies par les bots. C'est la seule sonde qui
// mesure le service rendu plutot que la sante d'une dependance.
func (bot *WatchdogBot) probeBotDelivery() (checkResult, map[string]wflog.Health) {
	r := checkResult{
		ID:     "bot-delivery",
		Label:  "Recuperation des donnees par les bots",
		Impact: "les bots ne recoivent plus rien, quelle que soit la source",
	}

	health, err := wflog.ReadHealth(wflog.Dir())
	if err != nil || len(health) == 0 {
		// Aucun etat publie : on ne sait pas, et on le dit. Confondre « je n'ai
		// pas pu regarder » avec « tout va bien » est exactement le defaut que
		// cette sonde corrige.
		r.Status = statusWarn
		r.Detail = "aucun etat de bot publie — verification impossible"
		return r, nil
	}

	var failing, stale []string
	working, unknown := 0, 0

	for name, h := range health {
		age, ok := h.Age()
		if !ok || age > healthMaxAge {
			stale = append(stale, fmt.Sprintf("%s (%s)", name, describeAge(age, ok)))
			continue
		}

		switch h.Assess() {
		case wflog.VerdictFailing:
			detail := name
			if h.LastErrorID != "" {
				detail += " " + h.LastErrorID
			}
			failing = append(failing, fmt.Sprintf("%s, %d echec(s)", detail, h.ConsecutiveFailures))
		case wflog.VerdictWorking:
			working++
		default:
			// Aucune preuve dans un sens ni dans l'autre : on ne compte ce bot
			// ni comme sain ni comme en panne. Le confondre avec une panne a
			// produit 7 fausses alertes le 2026-08-21.
			unknown++
		}
	}

	sort.Strings(failing)
	sort.Strings(stale)

	switch {
	case len(failing) > 0:
		r.Status = statusDown
		r.Detail = "bots sans donnees: " + strings.Join(failing, " · ")
	case working == 0 && unknown == 0:
		r.Status = statusWarn
		r.Detail = "aucun etat recent: " + strings.Join(stale, " · ")
	case working == 0:
		r.Status = statusWarn
		r.Detail = fmt.Sprintf("%d bot(s) sans preuve exploitable — verification impossible", unknown)
	default:
		r.Detail = fmt.Sprintf("%d bot(s) alimente(s), aucune erreur", working)
		if unknown > 0 {
			r.Detail += fmt.Sprintf(" ; %d sans preuve (source independante)", unknown)
		}
		if len(stale) > 0 {
			r.Detail += " ; etat ancien pour " + strings.Join(stale, " · ")
		}
		r.Status = statusOK
	}

	return r, health
}

// reconcile corrige les verdicts des sondes de source a la lumiere de ce que
// les bots obtiennent vraiment.
//
// Deux incoherences sont traitees, dans les deux sens :
//
//   - **Alarmisme** : warframestat est fige, mais le repli couvre et les bots
//     livrent. C'est une degradation, pas une panne. Annoncer « les bots ne
//     voient plus rien » alors que les notifications arrivent detruit la
//     confiance dans toutes les alertes suivantes.
//   - **Angle mort** : les sources repondent, mais un bot ne recoit rien. La
//     panne est ailleurs (configuration, filtre, livraison) et doit quand meme
//     etre annoncee.
func reconcileWithReality(results []checkResult, health map[string]wflog.Health) []checkResult {
	fallbackOK := false
	for _, c := range results {
		if c.ID == "de-worldstate" && c.Status == statusOK {
			fallbackOK = true
		}
	}

	// Un bot est « couvert » s'il a recupere des donnees recemment, peu importe
	// la source employee.
	// Seuls les bots dont on a une preuve comptent. Un bot sans preuve
	// exploitable — l'arbitrage, qui a sa propre source — ne doit ni valider ni
	// invalider le verdict.
	covered, judged := 0, 0
	for _, h := range health {
		if age, ok := h.Age(); !ok || age > healthMaxAge {
			continue
		}
		switch h.Assess() {
		case wflog.VerdictWorking:
			covered++
			judged++
		case wflog.VerdictFailing:
			judged++
		}
	}
	botsDelivering := judged > 0 && covered == judged

	// Les deux sondes qui ne mesurent que la source primaire. Leur verdict ne
	// dit rien du service rendu tant que le repli existe : c'est exactement la
	// confusion qui a produit une alerte mensongere pendant 5 h 18.
	primaryOnly := map[string]bool{
		"worldstate-freshness": true,
		"warframestat-content": true,
	}

	for i := range results {
		if !primaryOnly[results[i].ID] || results[i].Status == statusOK {
			continue
		}

		if fallbackOK && botsDelivering {
			// Verifie, pas suppose : le repli repond ET les bots recoivent.
			//
			// Statut OK, donc AUCUNE alerte. Ce n'est pas de la complaisance,
			// c'est la definition : si le service rendu est intact, il n'y a
			// pas d'incident. Le repli existe precisement pour transformer une
			// panne amont en non-evenement.
			//
			// Sans cette regle, warframestat dans son regime du 2026-08-21
			// — fige plusieurs heures, frais 10 minutes, en boucle — produisait
			// une alerte et un retablissement toutes les six heures, soit
			// ~8 messages par jour pour quelque chose que l'utilisateur ne
			// subit pas. Une alerte sans consequence apprend a ignorer les
			// alertes.
			//
			// L'information n'est pas perdue pour autant : elle reste dans le
			// journal structure et dans health-<bot>.json.
			results[i].Status = statusOK
			results[i].Impact = ""
			results[i].Detail += fmt.Sprintf(" — repli actif, %d bots servis, aucune consequence", covered)
		} else if fallbackOK {
			results[i].Status = statusWarn
			results[i].Impact = "le repli Digital Extremes repond, mais tous les bots ne recoivent pas encore"
		}
		// Sans repli fonctionnel, le verdict d'origine tient : c'est bien une
		// panne, et la consequence annoncee est exacte.
	}

	return results
}

// describeAge rend l'anciennete lisible, y compris quand elle est inconnue.
func describeAge(age time.Duration, ok bool) string {
	if !ok {
		return "horodatage illisible"
	}
	return "silencieux depuis " + roundedAge(age)
}

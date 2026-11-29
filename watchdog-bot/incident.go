package main

// Machine a etats des incidents.
//
// Trois regles, chacune contre un defaut precis d'un systeme d'alerte naif :
//
//  1. On annonce les TRANSITIONS, pas les etats. Une panne de 1 h 57 a 120 s de
//     periode produirait 58 messages identiques ; elle en produit deux ici,
//     celui du debut et celui de la fin.
//
//  2. Une anomalie doit se confirmer sur plusieurs cycles avant d'etre
//     annoncee, et son retablissement aussi. Un hoquet reseau de 200 ms ne
//     merite pas de reveiller qui que ce soit.
//
//  3. Toutes les transitions d'un meme cycle tiennent dans UN message. Quand
//     tout tombe en meme temps — ce qui est le cas typique — on veut un rapport,
//     pas six notifications a recoller soi-meme.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"sort"
	"strings"
	"time"

	wflog "warframe-log"
)

const statePath = "watchdog_state.json"

// checkState est ce qu'on retient d'une sonde entre deux cycles. Persiste sur
// disque : un redemarrage du watchdog ne doit ni reannoncer un incident en
// cours, ni oublier d'annoncer son retablissement.
type checkState struct {
	// Announced est le dernier etat porte a la connaissance de l'utilisateur,
	// a distinguer du dernier etat observe.
	Announced checkStatus `json:"announced"`

	ConsecutiveFail int `json:"consecutive_fail"`
	ConsecutiveOK   int `json:"consecutive_ok"`

	Since      time.Time `json:"since,omitempty"`
	LastDetail string    `json:"last_detail,omitempty"`

	// LogID relie ce message Discord aux lignes du journal structure. Sans ce
	// lien, une alerte et sa cause restent deux mondes separes : on lit
	// « ERR-3F9A2C » dans Discord, on le grep dans logs/*.jsonl.
	LogID string `json:"log_id,omitempty"`
}

// transition decrit un changement a annoncer.
type transition struct {
	Result   checkResult
	Previous checkStatus
	Since    time.Time
	LogID    string
}

func (bot *WatchdogBot) reconcile(ctx context.Context, results []checkResult) {
	bot.reconcileWith(results, func(detailed, simple DiscordEmbed, _ bool) {
		bot.broadcast(ctx, detailed, simple)
	})
}

// reconcileWith porte toute la decision et delegue l'envoi. La separation
// existe pour que la machine a etats soit testable sans reseau ni Discord :
// c'est la partie du systeme ou une erreur se paie en spam ou en silence.
func (bot *WatchdogBot) reconcileWith(results []checkResult, emit func(detailed, simple DiscordEmbed, critical bool)) {
	var opened, closed, escalated []transition
	now := time.Now()

	for _, r := range results {
		st, ok := bot.state[r.ID]
		if !ok {
			st = &checkState{Announced: statusOK}
			bot.state[r.ID] = st
		}
		st.LastDetail = r.Detail

		if r.Status == statusOK {
			st.ConsecutiveOK++
			st.ConsecutiveFail = 0

			if st.Announced != statusOK && st.ConsecutiveOK >= bot.config.SuccessesBeforeRecovery {
				closed = append(closed, transition{Result: r, Previous: st.Announced, Since: st.Since, LogID: st.LogID})
				wflog.Event("recovery", map[string]any{
					"probe":  r.ID,
					"log_id": st.LogID,
					"outage": now.Sub(st.Since).String(),
				})
				st.Announced = statusOK
				st.Since = time.Time{}
				st.LogID = ""
			}
			continue
		}

		st.ConsecutiveFail++
		st.ConsecutiveOK = 0

		switch {
		case st.Announced == statusOK && st.ConsecutiveFail >= bot.config.FailuresBeforeAlert:
			st.Announced = r.Status
			st.Since = now
			st.LogID = wflog.Error("incident", errors.New(r.Detail), map[string]any{
				"probe":  r.ID,
				"label":  r.Label,
				"status": r.Status.label(),
				"impact": r.Impact,
			})
			opened = append(opened, transition{Result: r, Previous: statusOK, Since: now, LogID: st.LogID})

		case st.Announced == statusWarn && r.Status == statusDown:
			// Aggravation : un degrade qui devient une panne franche merite
			// d'etre redit. L'inverse (panne -> degrade) ne le merite pas, on
			// attend le retablissement complet.
			escalated = append(escalated, transition{Result: r, Previous: statusWarn, Since: st.Since, LogID: st.LogID})
			st.Announced = statusDown
		}
	}

	bot.saveState()

	if len(opened)+len(closed)+len(escalated) == 0 {
		return
	}

	emit(
		buildIncidentEmbed(opened, escalated, closed, now),
		buildSimpleEmbed(opened, escalated, closed, now),
		anyCritical(opened, escalated),
	)
}

func anyCritical(groups ...[]transition) bool {
	for _, g := range groups {
		for _, t := range g {
			if t.Result.Status == statusDown {
				return true
			}
		}
	}
	return false
}

// Deux niveaux de message pour deux publics.
//
// Le salon de surveillance recoit le rapport complet : detail de chaque sonde,
// consequence, duree d'indisponibilite. C'est la qu'on va comprendre ce qui se
// passe.
//
// Les autres salons recoivent une ligne par incident, sans detail technique.
// Ils sont dedies au contenu de jeu ; on veut y savoir qu'il y a un probleme
// sans les transformer en console d'exploitation.
func buildIncidentEmbed(opened, escalated, closed []transition, now time.Time) DiscordEmbed {
	return buildEmbed(opened, escalated, closed, now, true)
}

func buildSimpleEmbed(opened, escalated, closed []transition, now time.Time) DiscordEmbed {
	return buildEmbed(opened, escalated, closed, now, false)
}

func buildEmbed(opened, escalated, closed []transition, now time.Time, detailed bool) DiscordEmbed {
	var b strings.Builder

	// Les en-tetes de section ne servent qu'a separer plusieurs groupes. Avec un
	// seul groupe ils repetent mot pour mot le titre de l'embed : « Incident »
	// affiche deux fois de suite, ce qui donne l'impression d'un bug d'affichage.
	groups := 0
	for _, g := range [][]transition{opened, escalated, closed} {
		if len(g) > 0 {
			groups++
		}
	}
	withHeaders := groups > 1

	write := func(title string, ts []transition, recovery bool) {
		if len(ts) == 0 {
			return
		}
		sort.Slice(ts, func(i, j int) bool { return ts[i].Result.Label < ts[j].Result.Label })

		if b.Len() > 0 {
			b.WriteString("\n")
		}
		if withHeaders {
			b.WriteString(title + "\n")
		}

		for _, t := range ts {
			icon := t.Result.Status.icon()
			if recovery {
				icon = "✅"
			}

			if !detailed {
				fmt.Fprintf(&b, "%s %s\n", icon, t.Result.Label)
				continue
			}

			fmt.Fprintf(&b, "%s **%s**\n%s\n", icon, t.Result.Label, t.Result.Detail)

			if recovery && !t.Since.IsZero() {
				fmt.Fprintf(&b, "_Indisponible pendant %s._\n", roundedAge(now.Sub(t.Since)))
			} else if !recovery && t.Result.Impact != "" {
				fmt.Fprintf(&b, "_Consequence : %s._\n", t.Result.Impact)
			}
			if t.LogID != "" {
				// L identifiant relie ce message aux lignes du journal:
				// on le grep dans logs/*.jsonl pour avoir le contexte complet.
				fmt.Fprintf(&b, "`%s`\n", t.LogID)
			}
		}
	}

	write("__Incident__", opened, false)
	write("__Aggravation__", escalated, false)
	write("__Retabli__", closed, true)

	title := "Incident"
	color := 0xC0392B // rouge
	switch {
	case len(opened) == 0 && len(escalated) == 0:
		title = "Retour a la normale"
		color = 0x2ECC71 // vert
	case !anyCritical(opened, escalated):
		title = "Service degrade"
		color = 0xE67E22 // orange
	}

	footer := "Warframe · Watchdog"
	if !detailed {
		footer = "Detail dans le salon de surveillance"
	}

	description := b.String()
	// Discord refuse une description au-dela de 4096 caracteres. On tronque sur
	// une frontiere de ligne plutot que de perdre tout le message.
	if len(description) > 4000 {
		cut := strings.LastIndex(description[:4000], "\n")
		if cut < 0 {
			cut = 4000
		}
		description = description[:cut] + "\n_… rapport tronque._"
	}

	return DiscordEmbed{
		Author:      &DiscordEmbedAuthor{Name: "Surveillance", IconURL: watchdogIcon},
		Title:       title,
		Description: description,
		Color:       color,
		Footer:      &DiscordEmbedFooter{Text: footer},
		Timestamp:   now.Format(time.RFC3339),
	}
}

const watchdogIcon = "https://static.wikia.nocookie.net/warframe/images/4/47/Lotus.png"

func (bot *WatchdogBot) loadState() {
	data, err := os.ReadFile(statePath)
	if err != nil {
		return // premier demarrage : tout est repute sain
	}

	var loaded map[string]*checkState
	if err := json.Unmarshal(data, &loaded); err != nil {
		log.Printf("⚠️  etat precedent illisible, on repart de zero: %v", err)
		return
	}

	bot.state = loaded
	inFlight := 0
	for _, st := range loaded {
		if st.Announced != statusOK {
			inFlight++
		}
	}
	if inFlight > 0 {
		log.Printf("📂 etat rechargé: %d incident(s) toujours ouvert(s)", inFlight)
	}
}

func (bot *WatchdogBot) saveState() {
	if bot.dryRun {
		return // un test a blanc ne doit rien persister
	}

	data, err := json.MarshalIndent(bot.state, "", "  ")
	if err != nil {
		log.Printf("⚠️  etat non serialisable: %v", err)
		return
	}

	if err := os.WriteFile(statePath, data, 0o644); err != nil {
		// Sans persistance, un redemarrage reannonce tout. On le dit.
		log.Printf("⚠️  etat non persiste (%v) — un redemarrage reannoncera les incidents en cours", err)
	}
}

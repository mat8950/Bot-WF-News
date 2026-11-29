// Package wflog ecrit un journal structure sur disque, en plus du flux
// standard capture par systemd.
//
// Motif : jusqu'ici tout le diagnostic passait par `journalctl`, c'est-a-dire
// par du texte libre a relire a la main. Quand un bot se tait, on veut pouvoir
// repondre a « qu'est-ce qui a echoue, quand, sur quelle source » sans relire
// des heures de sortie console.
//
// Trois proprietes, chacune demandee explicitement :
//
//  1. **Structure** — une ligne JSON par evenement (JSON Lines), lisible par
//     `jq` et greppable.
//  2. **Identifiant d'erreur** — chaque erreur recoit un identifiant court et
//     unique, imprime a la fois dans le fichier et dans le message Discord. On
//     lit « ERR-3F9A2C » dans Discord, on le grep dans le journal, on a le
//     contexte complet. Sans ce lien, une alerte Discord et sa cause dans les
//     logs restent deux mondes separes.
//  3. **Retention bornee** — 60 jours par defaut. Un journal qui remplit le
//     disque finit par tuer le service qu'il devait aider a diagnostiquer.
//  4. **Taille bornee** (2026-11-29) — l'age seul ne suffit pas : un bot pris
//     dans une boucle d'erreurs peut ecrire en une journee plus que soixante
//     jours normaux. Le dossier entier est plafonne (50 Mo par defaut, tous
//     bots confondus) et le fichier du jour de chaque bot aussi (un dixieme du
//     budget). Ce plafond s'inscrit dans le budget de 125 Mo fixe pour tout ce
//     que le bot ecrit sur le VPS.
//
// Le flux standard reste intact : `log.Printf` continue d'aller vers systemd,
// et est en plus capture ici. Aucun appel existant n'a eu besoin d'etre
// reecrit.
package wflog

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// DefaultMaxTotalMB est le budget du dossier de journaux, tous bots confondus.
// Budget disque du bot sur le VPS, 125 Mo au total : 60 Mo de journal systemd
// (namespace warframe), 50 Mo ici, et moins de 1 Mo de fichiers d'etat.
const DefaultMaxTotalMB = 50

// Level classe un evenement.
type Level string

const (
	LevelInfo  Level = "info"
	LevelWarn  Level = "warn"
	LevelError Level = "error"
)

// Entry est une ligne du journal. Les champs fixes viennent en premier pour
// que la lecture brute reste supportable sans outil.
type Entry struct {
	Time    string         `json:"ts"`
	Level   Level          `json:"level"`
	Bot     string         `json:"bot"`
	Message string         `json:"msg"`
	LogID   string         `json:"log_id,omitempty"`
	Event   string         `json:"event,omitempty"`
	Fields  map[string]any `json:"fields,omitempty"`
}

// Logger ecrit dans un fichier par jour et purge les anciens.
type Logger struct {
	mu sync.Mutex

	bot       string
	dir       string
	retention time.Duration

	file *os.File
	day  string // date du fichier ouvert, pour detecter le changement de jour

	// Bornes de taille. maxTotal plafonne le dossier entier, tous bots
	// confondus ; maxFile plafonne le fichier du jour de ce bot.
	maxTotal int64
	maxFile  int64

	written   int64     // taille du fichier du jour, pour appliquer maxFile
	full      bool      // fichier du jour plein : plus rien jusqu'a minuit UTC
	lastPurge time.Time // derniere purge lancee, pour la purge horaire

	// passthrough recoit une copie de ce que le log standard emet, pour que
	// systemd continue de tout voir.
	//
	// INVARIANT : bot et passthrough sont ecrits **uniquement** dans Init, avant
	// que la moindre goroutine ne demarre — Init est la premiere instruction de
	// chaque main(). Ils sont donc lus sans verrou. Tous les autres champs
	// peuvent changer ensuite (rotate remet dir a "" quand le fichier devient
	// inouvrable, SetLimits change les bornes) et ne se lisent que sous mu, hors
	// Init.
	passthrough io.Writer
}

var (
	defaultMu sync.RWMutex
	def       *Logger
)

// Init installe le journal et branche le log standard dessus.
//
// dir vide desactive l'ecriture fichier : le bot continue de tourner
// normalement, il perd juste le journal structure. Un bot ne doit jamais
// s'arreter parce qu'il n'a pas pu ecrire un log.
func Init(bot, dir string, retention time.Duration) *Logger {
	if retention <= 0 {
		retention = 60 * 24 * time.Hour
	}

	maxTotal := MaxTotal()
	l := &Logger{
		bot:         bot,
		dir:         dir,
		retention:   retention,
		maxTotal:    maxTotal,
		maxFile:     fileCap(maxTotal),
		passthrough: os.Stderr,
	}

	if dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			fmt.Fprintf(os.Stderr, "⚠️  journal desactive, dossier %s inaccessible: %v\n", dir, err)
			l.dir = ""
		} else {
			l.lastPurge = time.Now()
			purgeDir(l.dir, l.retention, l.maxTotal, l.lastPurge)
		}
	}

	// Le log standard continue vers systemd et alimente en plus le journal
	// structure. Les appels log.Printf existants n'ont pas eu a etre reecrits.
	log.SetOutput(l)
	log.SetFlags(0) // l'horodatage est porte par l'entree JSON

	defaultMu.Lock()
	def = l
	defaultMu.Unlock()

	return l
}

// Write implemente io.Writer pour capturer le log standard.
func (l *Logger) Write(p []byte) (int, error) {
	msg := strings.TrimRight(string(p), "\n")

	// On devine le niveau depuis le pictogramme deja utilise par les bots,
	// plutot que d'imposer une reecriture de tous les appels existants.
	level := LevelInfo
	switch {
	case strings.Contains(msg, "❌"):
		level = LevelError
	case strings.Contains(msg, "⚠️"):
		level = LevelWarn
	}

	l.write(Entry{Level: level, Message: msg})

	if l.passthrough != nil {
		return l.passthrough.Write(p)
	}
	return len(p), nil
}

// Error journalise une erreur et rend son identifiant, a afficher partout ou
// l'erreur est signalee — notamment dans Discord.
func Error(event string, err error, fields map[string]any) string {
	l := current()
	if l == nil {
		return ""
	}
	return l.Error(event, err, fields)
}

func (l *Logger) Error(event string, err error, fields map[string]any) string {
	id := newLogID()

	if fields == nil {
		fields = map[string]any{}
	}
	if err != nil {
		fields["error"] = err.Error()
	}

	msg := event
	if err != nil {
		msg = fmt.Sprintf("%s: %v", event, err)
	}

	l.write(Entry{
		Level:   LevelError,
		Message: msg,
		LogID:   id,
		Event:   event,
		Fields:  fields,
	})

	// Visible aussi dans systemd, avec l'identifiant, pour que les deux vues
	// racontent la meme histoire.
	if l.passthrough != nil {
		fmt.Fprintf(l.passthrough, "❌ [%s] %s\n", id, msg)
	}

	return id
}

// Event journalise un evenement notable sans erreur (bascule de source,
// livraison, incident ouvert ou ferme).
func Event(event string, fields map[string]any) {
	if l := current(); l != nil {
		l.write(Entry{Level: LevelInfo, Event: event, Message: event, Fields: fields})
	}
}

func (l *Logger) write(e Entry) {
	if l == nil {
		return
	}

	// Tout l'acces aux champs partages se fait sous le verrou, y compris la
	// lecture de l.dir. Une lecture hors verrou serait une course avec rotate(),
	// qui met l.dir a "" quand le fichier devient inouvrable — et l'orchestrateur
	// journalise depuis une goroutine par bot surveille.
	l.mu.Lock()
	defer l.mu.Unlock()

	if l.dir == "" {
		return
	}

	e.Time = time.Now().UTC().Format(time.RFC3339)
	e.Bot = l.bot
	if e.Level == "" {
		e.Level = LevelInfo
	}

	line, err := json.Marshal(e)
	if err != nil {
		return // une entree non serialisable ne doit pas faire tomber le bot
	}

	if err := l.rotate(); err != nil {
		return
	}
	l.maybePurge()

	if l.full {
		return // le flux systemd garde tout ; seul le fichier est plafonne
	}
	if l.maxFile > 0 && l.written+int64(len(line))+1 > l.maxFile {
		// Une derniere ligne explique le silence, sinon on croirait le bot
		// arrete. Elle depasse le plafond de quelques octets, une seule fois.
		l.full = true
		marker, _ := json.Marshal(Entry{
			Time:  e.Time,
			Level: LevelWarn,
			Bot:   l.bot,
			Message: fmt.Sprintf("⚠️ journal du jour plein (%s) : la suite n'est plus ecrite "+
				"ici jusqu'a minuit UTC, elle reste dans journalctl", humanSize(l.maxFile)),
		})
		n, _ := l.file.Write(append(marker, '\n'))
		l.written += int64(n)
		return
	}

	n, _ := l.file.Write(append(line, '\n'))
	l.written += int64(n)
}

// maybePurge relance la purge une fois par heure. Elle tournait seulement au
// demarrage et au changement de jour, ce qui suffit pour l'age mais pas pour la
// taille : un bot bavard depasserait le budget pendant toute une journee.
// Appelee sous mu.
func (l *Logger) maybePurge() {
	if time.Since(l.lastPurge) < time.Hour {
		return
	}
	l.lastPurge = time.Now()
	go purgeDir(l.dir, l.retention, l.maxTotal, l.lastPurge)
}

// rotate ouvre le fichier du jour, en changeant au passage de minuit. Un
// fichier par jour rend la purge triviale et evite un fichier unique qui
// grossit sans fin.
func (l *Logger) rotate() error {
	day := time.Now().UTC().Format("2006-01-02")
	if l.file != nil && l.day == day {
		return nil
	}

	if l.file != nil {
		l.file.Close()
		l.file = nil
	}

	path := filepath.Join(l.dir, fmt.Sprintf("%s-%s.jsonl", l.bot, day))
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		fmt.Fprintf(os.Stderr, "⚠️  journal non ouvrable (%s): %v\n", path, err)
		l.dir = "" // on arrete d'essayer plutot que de bruiter a chaque ligne
		return err
	}

	l.file = f
	l.day = day

	// Un redemarrage en cours de journee reprend le fichier du jour : sa taille
	// compte deja dans le plafond.
	l.written = 0
	if info, err := f.Stat(); err == nil {
		l.written = info.Size()
	}
	l.full = l.maxFile > 0 && l.written >= l.maxFile

	// Changement de jour: bon moment pour purger, sans tache planifiee.
	// Les valeurs sont copiees: la goroutine ne touche plus au Logger.
	l.lastPurge = time.Now()
	go purgeDir(l.dir, l.retention, l.maxTotal, l.lastPurge)
	return nil
}

// purgeDir applique les deux bornes du dossier de journaux. Volontairement
// tolerante : un fichier non supprimable ne doit pas interrompre le service.
//
//  1. L'age : tout journal plus vieux que la retention part.
//  2. La taille : tant que le dossier depasse maxTotal, les journaux les plus
//     anciens partent en premier, quel que soit le bot.
//
// Les fichiers du jour ne sont jamais supprimes pour la taille. D'autres bots
// les tiennent ouverts, et sous Linux un fichier ouvert puis supprime continue
// d'occuper le disque jusqu'a sa fermeture : l'effacer ne libererait rien et
// perdrait le journal. Leur taille est bornee a part, fichier par fichier
// (maxFile).
func purgeDir(dir string, retention time.Duration, maxTotal int64, now time.Time) {
	if dir == "" {
		return
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}

	type logFile struct {
		name string
		size int64
		mod  time.Time
	}

	cutoff := now.Add(-retention)
	today := "-" + now.UTC().Format("2006-01-02") + ".jsonl"

	var kept []logFile
	var total int64
	byAge := 0
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".jsonl") {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		if retention > 0 && !info.ModTime().After(cutoff) {
			if os.Remove(filepath.Join(dir, e.Name())) == nil {
				byAge++
				continue
			}
		}
		kept = append(kept, logFile{e.Name(), info.Size(), info.ModTime()})
		total += info.Size()
	}

	bySize := 0
	if maxTotal > 0 && total > maxTotal {
		sort.Slice(kept, func(i, j int) bool { return kept[i].mod.Before(kept[j].mod) })
		for _, f := range kept {
			if total <= maxTotal {
				break
			}
			if strings.HasSuffix(f.name, today) {
				continue
			}
			if os.Remove(filepath.Join(dir, f.name)) == nil {
				total -= f.size
				bySize++
			}
		}
	}

	if byAge > 0 {
		fmt.Fprintf(os.Stderr, "🧹 %d journal(aux) au-dela de %d jours supprime(s)\n",
			byAge, int(retention.Hours()/24))
	}
	if bySize > 0 {
		fmt.Fprintf(os.Stderr, "🧹 %d journal(aux) supprime(s) pour tenir le budget de %s\n",
			bySize, humanSize(maxTotal))
	}
}

// fileCap borne le fichier du jour d'un bot a un dixieme du budget du dossier :
// les dix processus (neuf bots et l'orchestrateur) y tiennent alors ensemble,
// meme si tous s'emballent le meme jour. 5 Mo pour le budget par defaut, quand
// une journee normale en ecrit une douzaine de Ko.
func fileCap(maxTotal int64) int64 {
	if maxTotal <= 0 {
		return 0
	}
	return maxTotal / 10
}

func humanSize(b int64) string {
	if b >= 1<<20 {
		return fmt.Sprintf("%d Mo", b>>20)
	}
	return fmt.Sprintf("%d Ko", b>>10)
}

// SetLimits ajuste les bornes du journal installe par Init. L'orchestrateur
// installe le sien avant d'avoir lu sa configuration : sans cela il garderait
// les valeurs par defaut quand log_retention_days ou log_max_total_mb changent,
// et purgerait le dossier commun avec d'autres bornes que les bots.
func SetLimits(retention time.Duration, maxTotalBytes int64) {
	l := current()
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if retention > 0 {
		l.retention = retention
	}
	if maxTotalBytes > 0 {
		l.maxTotal = maxTotalBytes
		l.maxFile = fileCap(maxTotalBytes)
		l.full = l.file != nil && l.maxFile > 0 && l.written >= l.maxFile
	}
}

// Close ferme proprement le fichier courant.
func (l *Logger) Close() {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.file != nil {
		l.file.Close()
		l.file = nil
	}
}

func current() *Logger {
	defaultMu.RLock()
	defer defaultMu.RUnlock()
	return def
}

// newLogID produit un identifiant court, lisible a voix haute et facile a
// grep : ERR-3F9A2C. Six caracteres hexadecimaux suffisent largement — on ne
// cherche pas l'unicite universelle, seulement de pouvoir relier un message
// Discord a une ligne de journal sur une fenetre de 60 jours.
func newLogID() string {
	var b [3]byte
	if _, err := rand.Read(b[:]); err != nil {
		// Repli sur l'horloge : un identifiant degrade vaut mieux que pas
		// d'identifiant, qui romprait le lien Discord <-> journal.
		return fmt.Sprintf("ERR-%06X", time.Now().UnixNano()&0xFFFFFF)
	}
	return "ERR-" + strings.ToUpper(hex.EncodeToString(b[:]))
}

// Dir renvoie le dossier de journal choisi par l'orchestrateur, ou un defaut
// relatif quand le bot tourne seul.
func Dir() string {
	if d := os.Getenv("WF_LOG_DIR"); d != "" {
		return d
	}
	return "logs"
}

// MaxTotal lit le budget du dossier de journaux transmis par l'orchestrateur
// (WF_LOG_MAX_TOTAL_MB, en Mo), DefaultMaxTotalMB sinon. Rendu en octets.
func MaxTotal() int64 {
	if v := os.Getenv("WF_LOG_MAX_TOTAL_MB"); v != "" {
		var mb int64
		if _, err := fmt.Sscanf(v, "%d", &mb); err == nil && mb > 0 {
			return mb << 20
		}
	}
	return DefaultMaxTotalMB << 20
}

// Retention lit la retention transmise par l'orchestrateur.
func Retention() time.Duration {
	if v := os.Getenv("WF_LOG_RETENTION_DAYS"); v != "" {
		var days int
		if _, err := fmt.Sscanf(v, "%d", &days); err == nil && days > 0 {
			return time.Duration(days) * 24 * time.Hour
		}
	}
	return 60 * 24 * time.Hour
}

// Trace ecrit une ligne visible dans systemd mais **absente du journal
// structure**.
//
// Reservee aux battements de coeur : « je verifie », « rien de neuf ». Mesure
// du 2026-08-21 : ces deux lignes representaient 882 des 895 entrees du bot
// fissures, soit 98 % du fichier. Elles ne portent aucune information — l'etat
// publie dans health-<bot>.json dit deja quand la derniere recuperation a
// reussi.
//
// Elles restent utiles en direct (`journalctl -f`) pour voir qu'un bot vit,
// d'ou le passage par la sortie d'erreur plutot que la suppression pure.
func Trace(format string, args ...any) {
	l := current()
	if l == nil || l.passthrough == nil {
		return
	}
	fmt.Fprintf(l.passthrough, format+"\n", args...)
}

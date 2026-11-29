package wflog

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// Seen est le registre de deduplication d'un bot : les identifiants deja
// annonces, chacun avec sa date d'annonce.
//
// Il remplace les map[string]bool d'origine, qui ne faisaient que grossir :
// seen_fissures.json comptait 4 551 identifiants le 2026-11-29, dont une
// poignee seulement concernait des fissures encore en cours. Sans date, rien ne
// pouvait etre purge sans risque.
//
// Regle de purge (Prune) : un identifiant est oublie quand son annonce date de
// plus de keep ET qu'il n'apparait plus dans le flux de l'API. La seconde
// condition est la garantie : tant qu'un contenu est en ligne, il reste connu,
// quelle que soit sa duree de vie. L'oublier plus tot le ferait annoncer une
// seconde fois.
type Seen struct {
	keep time.Duration
	at   map[string]time.Time
}

// NewSeen rend un registre vide.
func NewSeen(keep time.Duration) *Seen {
	return &Seen{keep: keep, at: make(map[string]time.Time)}
}

// LoadSeen lit le registre persiste dans path. Un fichier absent donne un
// registre vide, sans erreur. Un fichier illisible donne un registre vide et
// l'erreur, que l'appelant journalise.
//
// L'ancien format {"id": true} est accepte. Ses entrees n'ont pas de date : elles
// recoivent now, la date du chargement, et ne seront donc oubliees qu'au plus tot
// keep apres la migration, jamais avant. migrated en donne le nombre, pour que
// l'appelant reecrive le fichier au nouveau format sans attendre la prochaine
// annonce.
func LoadSeen(path string, keep time.Duration, now time.Time) (s *Seen, migrated int, err error) {
	s = NewSeen(keep)

	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return s, 0, nil
	}
	if err != nil {
		return s, 0, err
	}

	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return s, 0, fmt.Errorf("%s illisible: %w", path, err)
	}

	for id, value := range raw {
		var stamp string
		if json.Unmarshal(value, &stamp) == nil {
			if t, err := time.Parse(time.RFC3339, stamp); err == nil {
				s.at[id] = t
				continue
			}
		}

		var legacy bool
		if json.Unmarshal(value, &legacy) == nil && !legacy {
			continue // l'ancien format n'a jamais ecrit false ; rien a retenir
		}

		// Ancien format, ou valeur inattendue : l'identifiant est garde avec la
		// date du chargement. Le perdre risquerait une seconde annonce.
		s.at[id] = now.UTC()
		migrated++
	}
	return s, migrated, nil
}

// Has dit si l'identifiant a deja ete annonce.
func (s *Seen) Has(id string) bool {
	if s == nil {
		return false
	}
	_, ok := s.at[id]
	return ok
}

// Add enregistre une annonce.
func (s *Seen) Add(id string, at time.Time) {
	s.at[id] = at.UTC()
}

// Len rend le nombre d'identifiants retenus.
func (s *Seen) Len() int {
	if s == nil {
		return 0
	}
	return len(s.at)
}

// Prune oublie les identifiants annonces depuis plus de keep et absents du flux
// courant, et rend le nombre d'identifiants oublies.
//
// live doit etre la liste complete renvoyee par l'API au cycle en cours, avant
// tout filtrage : un contenu ecarte par les filtres aujourd'hui peut redevenir
// interessant si la configuration change. Ne jamais appeler Prune apres un echec
// de recuperation : on n'aurait alors aucune preuve de ce qui est en ligne.
func (s *Seen) Prune(now time.Time, live []string) int {
	if s == nil || s.keep <= 0 {
		return 0
	}

	online := make(map[string]struct{}, len(live))
	for _, id := range live {
		online[id] = struct{}{}
	}

	cutoff := now.Add(-s.keep)
	removed := 0
	for id, at := range s.at {
		if !at.Before(cutoff) {
			continue
		}
		if _, ok := online[id]; ok {
			continue
		}
		delete(s.at, id)
		removed++
	}
	return removed
}

// Save ecrit le registre de facon atomique : fichier temporaire puis
// renommage. L'ecriture directe d'origine (os.Create puis Encode) laissait un
// JSON tronque en cas d'arret brutal en pleine ecriture : au redemarrage le
// registre etait illisible, donc vide, et tout ce qui etait en ligne etait
// annonce une seconde fois.
func (s *Seen) Save(path string) error {
	out := make(map[string]string, len(s.at))
	for id, at := range s.at {
		out[id] = at.UTC().Format(time.RFC3339)
	}

	data, err := json.Marshal(out) // cles triees : fichier stable d'une ecriture a l'autre
	if err != nil {
		return err
	}

	tmp, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name()) // sans effet une fois le renommage reussi

	if _, err := tmp.Write(append(data, '\n')); err != nil {
		tmp.Close()
		return err
	}
	// Meme droits que l'ancien os.Create, plutot que le 0600 de CreateTemp.
	if err := tmp.Chmod(0o644); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

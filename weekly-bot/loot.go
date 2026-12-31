package main

import (
	"log"
	"regexp"
	"slices"
	"strings"
)

// Les cles de loot sont les noms de fichiers des icones sans leur prefixe :
// "vectis", "nekros", "kuva", "formaomni", "shardtopaz".
func lootOfIcon(icon string) string {
	_, key, _ := strings.Cut(icon, "_")
	return key
}

// acrithisLoots : Acrithis precise le type de Riven, le calendrier non. "riven"
// vaut donc pour tous, "rivenmelee" pour un seul.
func acrithisLoots(item string, offer Offer) []string {
	loots := []string{lootOfIcon(offer.Icon)}
	if kind, ok := strings.CutSuffix(item, " riven mod"); ok {
		loots = append(loots, "riven"+iconSlug(kind))
	}
	return loots
}

// allLoots liste toutes les cles connues, triees.
func allLoots() []string {
	known := map[string]bool{}
	for item, offer := range acrithisPool {
		for _, key := range acrithisLoots(item, offer) {
			known[key] = true
		}
	}
	for _, text := range calendarFR {
		if text.Icon != "" {
			known[lootOfIcon(text.Icon)] = true
		}
	}
	files, _ := icons.ReadDir("icons")
	for _, f := range files {
		if name := f.Name(); strings.HasPrefix(name, "f_") || strings.HasPrefix(name, "w_") {
			key, _, _ := strings.Cut(lootOfIcon(name), ".")
			known[key] = true
		}
	}
	keys := make([]string, 0, len(known))
	for key := range known {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	return keys
}

var roleID = regexp.MustCompile(`^[0-9]{17,20}$`)

// checkRoles ecarte les ID invalides, que Discord refuserait avec tout le
// message, et signale les cles inconnues, qui ne pinguraient jamais.
func (c *Config) checkRoles() {
	for _, roles := range []map[string]string{c.PingRoles, c.LootRoles} {
		for key, role := range roles {
			if role != "" && !roleID.MatchString(role) {
				log.Printf("⚠️ Role invalide pour %q: un ID Discord est attendu", key)
				delete(roles, key)
			}
		}
	}
	known := allLoots()
	for key, role := range c.LootRoles {
		name := key
		if module, rest, ok := strings.Cut(key, ":"); ok {
			name = rest
			if !slices.ContainsFunc(modules, func(m weeklyModule) bool { return m.Key == module }) {
				name = key
			}
		}
		// Un objet sorti apres cette version reste pinguable : simple avertissement.
		if role != "" && !slices.Contains(known, name) {
			log.Printf("⚠️ loot_roles: cle inconnue %q (liste: weekly-bot -loots)", key)
		}
	}
}

// rolesFor reunit le role du module et ceux de ses objets, sans doublon.
func (c *Config) rolesFor(module string, loots []string) []string {
	var roles []string
	add := func(role string) {
		if role != "" && !slices.Contains(roles, role) {
			roles = append(roles, role)
		}
	}
	add(c.PingRoles[module])
	for _, loot := range loots {
		add(c.LootRoles[loot])
		add(c.LootRoles[module+":"+loot])
	}
	return roles
}

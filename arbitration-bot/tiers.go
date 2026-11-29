package main

import "strings"

// Node tier list, sourced from the Arbitration Goons community ranking.
// Overridable through "tiers" in the arbitration config.
var defaultTiers = map[string][]string{
	"S": {"Cinxia", "Casta"},
	"A": {"Seimeni", "Sechura", "Hydron", "Odin", "Helene"},
	"B": {"Tessera", "Ose", "Hyf", "Outer Terminus"},
	"C": {
		"Larzac", "Sinai", "Sangeru", "Gulliver", "Alator", "Stephano", "Io",
		"Kala-azar", "Lares", "Lith", "Paimon", "Callisto", "Bellinus",
		"Cerberus", "Spear", "Umbriel",
	},
	"D": {
		"Coba", "Kadesh", "Romula", "Rhea", "Berehynia", "Oestrus", "Proteus",
		"Xini", "Cytherean", "Stöfler", "Taranis", "Mithra", "Gaia", "Caelus",
		"Akkad",
	},
}

// tierIndex builds a node-name -> tier lookup. Node names are matched exactly
// (case-insensitively) on the bare name, so "Io" never collides with "Odin".
func tierIndex(tiers map[string][]string) map[string]string {
	index := make(map[string]string)
	for tier, nodes := range tiers {
		for _, node := range nodes {
			index[strings.ToLower(node)] = strings.ToUpper(tier)
		}
	}
	return index
}

// tierOf returns the tier of an arbitration's node, or "" when the node is not
// ranked (roughly half of the rotation is unlisted).
func (bot *ArbitrationBot) tierOf(arbitration *Arbitration) string {
	if arbitration == nil {
		return ""
	}
	return bot.tierByNode[strings.ToLower(arbitration.Node)]
}

// isPingTier reports whether a tier is one the user wants to be pinged for.
func (bot *ArbitrationBot) isPingTier(tier string) bool {
	if tier == "" {
		return false
	}
	for _, want := range bot.config.PingTiers {
		if strings.EqualFold(want, tier) {
			return true
		}
	}
	return false
}

// tierLabel renders a tier for display, including the unranked case.
func tierLabel(tier string) string {
	if tier == "" {
		return "—"
	}
	return tier
}

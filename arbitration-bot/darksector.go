package main

import "fmt"

// darkSectorBonus : bonus permanents d'un node Dark Sector, en pourcentage.
type darkSectorBonus struct {
	Resource       int // chance de drop des ressources
	Affinity       int // affinite, toutes armes
	Weapon         string
	WeaponAffinity int // affinite propre a la categorie d'arme
}

// Valeurs de l'export public du jeu (ExportRegions, darkSectorData). Les neuf
// defenses ont ete recoupees avec wiki.warframe.com/w/Dark_Sectors le 2026-12-24.
var darkSectorBonuses = map[string]darkSectorBonus{
	"ClanNode0":  {10, 10, "Fusils", 5},          // Romula (Venus)
	"ClanNode1":  {10, 10, "Fusils", 5},          // Malva (Venus)
	"ClanNode2":  {15, 12, "Mêlée", 8},           // Coba (Earth)
	"ClanNode3":  {15, 12, "Mêlée", 8},           // Tikal (Earth)
	"ClanNode4":  {20, 15, "Mêlée", 10},          // Sinai (Jupiter)
	"ClanNode5":  {20, 15, "Fusils à pompe", 10}, // Cameria (Jupiter)
	"ClanNode6":  {25, 18, "Pistolets", 12},      // Larzac (Europa)
	"ClanNode7":  {25, 18, "Mêlée", 12},          // Cholistan (Europa)
	"ClanNode8":  {20, 15, "Pistolets", 10},      // Kadesh (Mars)
	"ClanNode9":  {20, 15, "Pistolets", 10},      // Wahiba (Mars)
	"ClanNode10": {25, 18, "Mêlée", 13},          // Memphis (Phobos)
	"ClanNode11": {25, 18, "Fusils", 13},         // Zeugma (Phobos)
	"ClanNode12": {20, 15, "Fusils", 10},         // Caracol (Saturn)
	"ClanNode13": {20, 15, "Fusils à pompe", 10}, // Piscinas (Saturn)
	"ClanNode14": {25, 18, "Fusils", 13},         // Amarna (Sedna)
	"ClanNode15": {25, 18, "Mêlée", 13},          // Sangeru (Sedna)
	"ClanNode16": {25, 18, "Pistolets", 13},      // Ur (Uranus)
	"ClanNode17": {25, 18, "Mêlée", 13},          // Assur (Uranus)
	"ClanNode18": {30, 23, "Mêlée", 18},          // Akkad (Eris)
	"ClanNode19": {30, 23, "Pistolets", 18},      // Zabala (Eris)
	"ClanNode20": {30, 23, "Fusils à pompe", 18}, // Yursa (Neptune)
	"ClanNode21": {30, 23, "Fusils", 18},         // Kelashin (Neptune)
	"ClanNode22": {35, 26, "Mêlée", 21},          // Seimeni (Ceres)
	"ClanNode23": {35, 26, "Mêlée", 21},          // Gabii (Ceres)
	"ClanNode24": {35, 30, "Fusils", 25},         // Sechura (Pluto)
	"ClanNode25": {35, 30, "Pistolets", 25},      // Hieracon (Pluto)
}

// darkSectorDetail rend le bonus complet pour une alerte, "" hors Dark Sector.
func (a *Arbitration) darkSectorDetail() string {
	b, ok := darkSectorBonuses[a.NodeKey]
	if !ok {
		return ""
	}
	return fmt.Sprintf("**Bonus Dark Sector** : %s +%d %% affinité · toutes armes +%d %% affinité · ressources +%d %% de chance de drop",
		b.Weapon, b.WeaponAffinity, b.Affinity, b.Resource)
}

// darkSectorShort rend le seul bonus d'arme, pour une ligne du planning.
func (a *Arbitration) darkSectorShort() string {
	b, ok := darkSectorBonuses[a.NodeKey]
	if !ok {
		return ""
	}
	return fmt.Sprintf(" · %s +%d %%", b.Weapon, b.WeaponAffinity)
}

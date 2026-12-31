# Bot Warframe pour Discord

Des alertes Warframe en français dans tes salons Discord, avec un ping de rôle seulement pour ce qui t'intéresse.

![Schéma : les données publiques du jeu sont lues par un programme sur ton PC ou ton VPS, qui écrit dans tes salons Discord par webhook. Aucun bot à inviter.](docs/fonctionnement.png)

## Pas besoin d'inviter un bot

Tout passe par des **webhooks**, une fonction intégrée à Discord. Aucun bot ne rejoint ton serveur, et il n'y a ni token ni application Discord à créer. Il faut seulement pouvoir gérer les webhooks du salon, et une machine qui reste allumée (PC, VPS, Raspberry Pi).

> L'URL d'un webhook permet à n'importe qui d'écrire dans le salon : garde-la privée.

## Ce qu'il annonce

| Module | Contenu |
|---|---|
| Fissures | Fissures du Vide, Steel Path ou non, filtrées par mission et par node |
| Arbitrages | Mission en cours, préavis, planning 24 h + 12 h, calendrier en images sur 3 semaines |
| Invasions | Récompenses utiles : Forma, catalyseurs, armes Wraith et Vandal… |
| Chasse à l'Archonte | Boss et éclat de la semaine |
| Hotfix | Nouvelles mises à jour du jeu |
| Sortie, Baro Ki'Teer, reset hebdo | Désactivés par défaut |
| Watchdog | Prévient si une source ou un module tombe en panne |
| Hebdo (`weekly-bot`) | Circuit et Incarnons, calendrier 1999, stock d'Acrithis, en images. Désactivé par défaut |

> [!WARNING]
> `weekly-bot` est **tout récent**. Le stock d'Acrithis vient d'un relevé fait à la main par les joueurs sur le wiki : il peut arriver en retard.

## Installation

Il faut [Go](https://go.dev/dl/) 1.22 ou plus récent.

```bash
git clone https://github.com/mat8950/Bot-WF-News.git
cd Bot-WF-News
cp .env.example .env
cp config.json.example config.json
cp orchestrator-config.json.example orchestrator-config.json
bash build.sh       # Windows : build.bat
```

1. **Webhooks :** dans Discord, « Modifier le salon », « Intégrations », « Webhooks », puis copie l'URL dans `.env`. Supprime les lignes que tu n'utilises pas.
2. **Modules :** dans `orchestrator-config.json`, mets à `false` ceux que tu ne veux pas.
3. **Pings :** dans `config.json`, colle les ID de tes rôles et choisis tes missions. Un rôle vide = pas de ping.
   - **Loots hebdo :** dans `weekly_config.loot_roles`, un rôle par objet (`"kuva"`, `"vectis"`, `"nekros"`…). `"acrithis:kuva"` ne ping que pour Acrithis. Liste complète : `./weekly-bot/weekly-bot -loots`
4. **Lancement :** `./orchestrator/orchestrator`

Pour essayer les arbitrages sans webhook, sans rien envoyer sur Discord :

```bash
cd arbitration-bot
WF_CONFIG_PATH=../config.json ./arbitration-bot -dry-run -once
```

## Sources

Merci à ceux qui rendent ces données accessibles :

- [warframestat.us](https://docs.warframestat.us) et [warframe-worldstate-data](https://github.com/WFCD/warframe-worldstate-data), par la Warframe Community Developers (WFCD) : état du jeu, noms des missions et des nodes
- [API officielle de Warframe](https://api.warframe.com/cdn/worldState.php), par Digital Extremes : source de secours
- [browse.wf](https://browse.wf) : planning des arbitrages ([arbys.txt](https://browse.wf/arbys.txt))
- Arbitration Goons : classement des arbitrages par tier
- [arbi.guide](https://arbi.guide) : infos et cartes d'arbitrage, pour choisir ses missions
- [Wiki officiel de Warframe](https://wiki.warframe.com) : bonus des Dark Sectors, armes d'invasion, stock d'Acrithis, calendrier 1999
- [warframe-public-export-plus](https://github.com/calamity-inc/warframe-public-export-plus), par Calamity : textes français et icônes de `weekly-bot`
- [Noto Sans](https://github.com/notofonts/latin-greek-cyrillic) (licence OFL) : police des images de `weekly-bot`
- [Wiki Fandom de Warframe](https://warframe.fandom.com) : icônes affichées dans les messages
- [Notes de mise à jour](https://www.warframe.com/patch-notes) : liens des hotfix
- [golang.org/x/image](https://pkg.go.dev/golang.org/x/image) : dessin du calendrier

## Licence

Le code est ouvert : tu peux l'utiliser, le modifier et le partager gratuitement. **Il est interdit de le vendre ou de s'en servir pour un service payant.** Texte complet : [PolyForm Noncommercial 1.0.0](LICENSE.md).

La licence couvre le code de ce dépôt, pas les données ni les images des sources ci-dessus.

Projet de fan, non affilié à Digital Extremes. Warframe et ses images appartiennent à Digital Extremes.

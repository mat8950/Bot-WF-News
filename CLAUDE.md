# CLAUDE.md

This file provides guidance to Claude Code (claude.ai/code) when working with code in this repository.

## Project Overview
Warframe News Monitor Bot - Discord notification bot that monitors Warframe Archon Hunts, Hotfixes, and Invasions with role-based pings and weekly recaps.

## Core Architecture

### Orchestrator System
- **Architecture**: Multiple independent bots managed by orchestrator
- **Bot Separation**: Each content type has its own bot binary with independent polling intervals
- **Auto-Restart**: Orchestrator monitors and restarts failed bots automatically
- **Config Distribution**: The orchestrator loads the root `.env` into its own
  environment, which every bot inherits, and exports `WF_CONFIG_PATH` pointing
  at the root `config.json`. Bots fall back to a local `config.json` only when
  run standalone. Adding a bot means adding one line to `botSpecs`.
- **Absolute binary_path**: resolved with `filepath.Abs` at startup — `exec`
  resolves a relative command path against `cmd.Dir`, which would look for each
  bot inside its own directory twice over.
- **Graceful Shutdown**: All bots stop cleanly on SIGINT/SIGTERM

**Individual Bots:**
- **Archon Hunt Bot** (`archon-hunt-bot/`): Polls hourly; announces each weekly hunt
  once (dedup on the hunt id), within the hour after the Monday 00:00 UTC reset. A
  failed delivery is retried at the next check (the former 24 h + "Monday only"
  rule lost the whole week on a single failure)
- **Hotfix Bot** (`hotfix-bot/`): Every `hotfix_interval` hours at :15 UTC (prod: 1 h; 4 h
  when unset). Until 2026-11-29 the value was read, then ignored: 4 h was hardcoded
- **Invasion Bot** (`invasion-bot/`): Polls every 5 minutes (`INVASION_POLL_INTERVAL_MINUTES`
  from the orchestrator; it reads only the invasion keys of `config.json`)
- **Fissures Bot** (`fissures-bot/`): Polls every 60 seconds for Steel Path fissures
- **Arbitration Bot** (`arbitration-bot/`): Polls every 60 seconds, arbitrations rotate hourly
- **Void Trader Bot** (`voidtrader-bot/`): Polls every 30 min; Baro visits every two weeks for 48h
- **Sortie Bot** (`sortie-bot/`): Polls hourly, the sortie rotates daily at 16:00 UTC
- **Reset Bot** (`reset-bot/`): Polls every 15 min; one weekly digest at the Monday 00:00 UTC reset
- **Weekly Bot** (`weekly-bot/`): Polls every 15 min; annonce une fois par semaine le
  Circuit (Incarnons), le calendrier 1999 et le stock d'Acrithis, un message par module.
  Un module deja annonce ne fait plus aucune requete avant le lundi suivant
- **Watchdog Bot** (`watchdog-bot/`): Polls every 2 min; surveille les sources et
  les canaux, annonce les pannes et leur retablissement. Ne poste aucun contenu
  de jeu.

**Orchestrator Configuration (`orchestrator-config.json`):**
```json
{
  "archon_hunt_enabled": true,
  "hotfix_enabled": true,
  "invasion_enabled": true,
  "fissures_enabled": true,
  "arbitration_enabled": true,
  "voidtrader_enabled": false,
  "sortie_enabled": false,
  "reset_enabled": false,
  "weekly_enabled": false,
  "watchdog_enabled": true,
  "archon_hunt_schedule": "weekly",
  "hotfix_interval": 1,
  "invasion_interval": 5,
  "fissures_interval": 60,
  "arbitration_interval": 60,
  "voidtrader_interval": 1800,
  "sortie_interval": 3600,
  "reset_interval": 900,
  "weekly_interval": 900,
  "watchdog_interval": 120,
  "log_retention_days": 60,
  "log_max_total_mb": 50,
  "binary_path": ".",
  "log_level": "info"
}
```

### API Integration
- **Archon Hunt endpoint**: https://api.warframestat.us/pc/archonHunt/
- **News endpoint**: https://api.warframestat.us/pc/news/ (for hotfix detection)
- **Invasions endpoint**: https://api.warframestat.us/pc/invasions/
- **Arbitration schedule**: https://browse.wf/arbys.txt (`<unix ts>,<node key>` per hour, precomputed through 2029)
- **Node lookup table**: https://raw.githubusercontent.com/WFCD/warframe-worldstate-data/master/data/solNodes.json
- **Official DE worldstate**: https://api.warframe.com/cdn/worldState.php — la source
  brute dont warframestat n'est qu'un parseur. Sert de **repli automatique** au bot
  fissures. L'ancienne URL `content.warframe.com/dynamic/worldState.php` est morte (404).
- **Mission type table**: https://raw.githubusercontent.com/WFCD/warframe-worldstate-data/master/data/missionTypes.json
  (traduit `MT_*` dans le vocabulaire de warframestat, celui de `watched_mission_types`)
- **Freshness probe**: `api.warframestat.us/pc/timestamp` — **le seul** moyen de detecter
  un worldstate fige. Le code HTTP, la validite du JSON et la supervision UptimeRobot de
  WFCD restent tous au vert pendant ce type de panne (constate le 2026-08-20, 1 h 57 de gel).
- **Note**: `api.warframestat.us/pc/arbitration` is broken upstream (always returns an expired `SolNode000`), hence the two-source resolution above
- **Data structures**: `ArchonHunt`, `NewsItem`, `Invasion` structs with comprehensive field mapping

### Key Components
- **WarframeBot**: Main bot structure coordinating all operations
- **API Client**: HTTP client with 30-second timeout for Warframe API calls
- **Tracking**: Separate tracking for invasions, hotfixes, and archon hunt weekly notifications
- **Discord Webhook**: Rich embed notifications with type-specific styling and role pings
- **Logger**: Thread-safe circular buffer keeping last 10 log entries
- **Configuration Manager**: Environment variables + optional JSON config override

### Implemented Configuration
**Environment Variables (.env file):**
- `ARCHON_HUNT_WEBHOOK_URL` - Archon Hunt Discord webhook URL (required)
- `HOTFIX_WEBHOOK_URL` - Hotfix Discord webhook URL (required)
- `INVASION_WEBHOOK_URL` - Invasion Discord webhook URL (required)
- `FISSURES_WEBHOOK_URL` - Fissures/Steel Path Discord webhook URL (required)
- `ARBITRATION_WEBHOOK_URL` - Arbitration Discord webhook URL (required, unless `-dry-run`)
- `VOIDTRADER_WEBHOOK_URL` - Void Trader webhook URL (only if `voidtrader_enabled`)
- `SORTIE_WEBHOOK_URL` - Sortie webhook URL (only if `sortie_enabled`)
- `RESET_WEBHOOK_URL` - Weekly reset digest webhook URL (only if `reset_enabled`)
- `WEEKLY_WEBHOOK_URL` - Weekly bot, salon general (only if `weekly_enabled`)
- `WEEKLY_CIRCUIT_WEBHOOK`, `WEEKLY_CALENDAR_WEBHOOK`, `WEEKLY_ACRITHIS_WEBHOOK` - Facultatifs :
  salon propre a un module, qui ne part alors plus dans le salon general, sauf si
  `weekly_config.also_general` vaut `true`. Sans suffixe `_URL`, a cause du watchdog
- `WATCHDOG_WEBHOOK_URL` - Canal propre du watchdog. **Facultatif** : sans lui, le
  watchdog diffuse dans les salons des autres bots (`broadcast`)
- `POLL_INTERVAL_SECONDS` - Individual bot polling interval (managed by orchestrator)

**Optional JSON Config (config.json):**

No top-level `poll_interval`: the legacy key (300, in seconds) was read by the
invasion bot as **minutes** and made it poll every 5 hours (fixed 2026-11-29).
Intervals come from `orchestrator-config.json` only.

```json
{
  "archon_roles": {
    "archon_general": "role_id",
    "archon_boreal": "role_id",
    "archon_nira": "role_id",
    "archon_amar": "role_id"
  },
  "hotfix_roles": {
    "hotfix_general": "role_id"
  },
  "invasion_roles": {
    "fieldron_role": "role_id",
    "detonite_role": "role_id",
    "catalyst_role": "role_id"
  },
  "invasion_webhooks": {
    "fieldron_role": "webhook_url",
    "detonite_role": "webhook_url",
    "catalyst_role": "webhook_url"
  },
  "arbitration_config": {
    "ping_tiers": ["S", "A"],
    "advance_notice_hours": 1,
    "ping_on_start": true,
    "quiet_mode": "b_tier_only",
    "upcoming_display": "high_tier",
    "upcoming_count": 3,
    "tiers": { "S": ["Cinxia"], "A": ["Hydron"], "B": [], "C": [], "D": [] },
    "ping_roles": {
      "general": "role_id",
      "tiers": { "S": "role_id", "A": "role_id" },
      "mission_types": {},
      "enemies": {},
      "nodes": {}
    }
  },
  "fissures_config": {
    "stale_threshold_minutes": 10,
    "primary_recheck_minutes": 10,
    "watched_nodes": ["node1", "node2"],
    "watched_mission_types": ["Survival", "Defense"],
    "only_steel_path": true,
    "ping_roles": {
      "mission_types": {
        "Survival": "role_id",
        "Defense": "role_id"
      }
    }
  }
}
```

### Core Functions Implemented
**main.go:**
- `main()` - Application entry point with graceful shutdown
- `loadConfiguration()` - Environment + JSON config loading with invasion role/webhook mappings
- `loadEnvFile()` - Manual .env parsing (no external dependencies)
- `WarframeBot.run()` - Main polling loop with 5-second display refresh
- `Logger` type - Thread-safe circular log buffer
- `displayStatus()` - Real-time terminal interface with status + recent logs

**warframe_api.go:**
- `checkAll()` - Master function coordinating all content type checks
- `checkArchonHunt()` - Weekly Monday archon hunt recap with boss avatar and crystal info
- `checkHotfixes()` - Hotfix detection from news API filtering for "hotfix" keywords
- `checkInvasions()` - Invasion monitoring with valuable reward filtering
- `fetchArchonHunt()` / `fetchNews()` / `fetchInvasions()` - HTTP API calls with context support
- `filterNewHotfixes()` / `filterNewInvasions()` - Duplicate prevention filtering
- `hasValuableReward()` - Invasion reward value assessment
- `saveSeenData()` / `loadSeenData()` - JSON persistence for duplicate prevention

**discord.go:**
- `sendArchonHuntNotification()` / `sendHotfixNotification()` / `sendInvasionNotification()` - Type-specific Discord notifications
- `createArchonHuntEmbed()` / `createHotfixEmbed()` / `createInvasionEmbed()` - Rich embed creation with type-specific styling
- `getArchonAvatarURL()` / `getArchonCrystal()` - Boss-specific avatars and crystal mappings
- `getInvasionRoleAndWebhook()` - Role and webhook mapping for invasion rewards
- `sendDiscordWebhook()` - Discord webhook POST with error handling

## Technology Stack
- **Language**: Go (single binary, no dependencies, excellent concurrency)
- **Architecture**: Single package with clean separation of concerns
- **HTTP Client**: Native `net/http` with 30-second timeout
- **Persistence**: JSON files for configuration override and seen data tracking
- **Concurrency**: Goroutines for graceful shutdown and concurrent operations
- **Deployment**: Single binary suitable for EC2 free tier

## Development Commands
**Local Development:**
- `.\orchestrator.exe` - Run orchestrator (launches all bots from project root, Windows)
- `cd orchestrator && go build -o orchestrator.exe && cd .. && .\orchestrator.exe` - Build and run orchestrator (Windows)

**Building for Production:**
```bash
# Build orchestrator for Linux
cd orchestrator
SET GOOS=linux
SET GOARCH=amd64
go build -o orchestrator
cd ..

# Build individual bots for Linux
cd archon-hunt-bot && SET GOOS=linux && SET GOARCH=amd64 && go build -o archon-hunt-bot && cd ..
cd hotfix-bot && SET GOOS=linux && SET GOARCH=amd64 && go build -o hotfix-bot && cd ..
cd invasion-bot && SET GOOS=linux && SET GOARCH=amd64 && go build -o invasion-bot && cd ..
cd fissures-bot && SET GOOS=linux && SET GOARCH=amd64 && go build -o fissures-bot && cd ..
cd arbitration-bot && SET GOOS=linux && SET GOARCH=amd64 && go build -o arbitration-bot && cd ..
```

## Implementation Details

### Feature System
1. **Archon Hunt**: Weekly Monday recap showing current boss, crystal, and missions with boss-specific avatar
2. **Hotfixes**: Real-time detection of hotfix announcements from news API with custom embeds
3. **Invasions**: Monitoring of valuable invasion rewards with role-based pings and specific webhooks
4. **Arbitration**: Hourly rotation resolved locally from a precomputed schedule + node table. Nodes are ranked S/A/B/C/D; only `ping_tiers` (S/A) trigger a role mention, one hour ahead plus again at start
5. **Void Trader**: Baro Ki'Teer visits every two weeks for 48h. Two events at most per visit: a heads-up `advance_notice_hours` before arrival, then the stock on arrival (the API only publishes `inventory` once he lands).
   **Dedup key = trader id + arrival time** (`visitKey`): the id is the SAME for every
   visit (`5d1e07a0a38e4a4fdd7cefca`, both sources). Keyed on the id alone, the visit of
   2026-08-21 swallowed every later one and the bot stayed silent until 2026-11-29
6. **Sortie**: Daily rotation at 16:00 UTC, three missions with their modifiers. Dedup on a single stored id — one sortie runs at a time, so the state file cannot grow
7. **Weekly reset**: One digest per week merging Teshin (Iron Wake), both Archimedea variants, the Nightwave weekly/elite acts and the clan initiative. Four independent fetches: a dead source degrades the digest and is named in it, rather than cancelling it. Triggered by the week *changing* (clan `week` counter, expiry fallbacks), not by a clock match — that survives restarts and a late API publish
8. **Repli automatique, 6 bots** (`warframe-worldstate/`) : le bot mesure la fraicheur de warframestat via
   `/pc/timestamp`. Au-dela de `stale_threshold_minutes`, il lit le worldstate de Digital
   Extremes et le traduit vers **la forme JSON de warframestat** — chaque bot garde donc ses
   structures et ses filtres, la bascule ne traverse aucune logique metier.

   | Bot | Cle DE | Etat |
   |---|---|---|
   | fissures | `ActiveMissions` | couvert |
   | invasion | `Invasions` | couvert |
   | hotfix | `Events` | couvert |
   | archon | `LiteSorties` | couvert |
   | sortie | `Sorties` | couvert |
   | voidtrader | `VoidTraders` | couvert (l'inventaire n'existe qu'a l'arrivee, des deux cotes) |
   | reset | `SeasonInfo`, `Conquests` | **non câble** : ni Teshin ni l'initiative de clan cote DE |
   | arbitrage | — | sans objet, source independante (`browse.wf`) |

   **L'identifiant est le meme des deux cotes** (`_id.$oid`, verifie dans `WorldStateObject.ts`
   du parseur WFCD puis sur donnees reelles : 18 news et 11 invasions communes sur 18 et 11),
   donc basculer ne renotifie rien. Le repli inverse existe aussi : si DE tombe, on revient sur
   warframestat. Le bot fissures a un flag `-source warframestat|de` pour forcer.

   **Piege du format DE** : une invasion sans recompense arrive en tableau vide (`[]`) et non en
   objet vide — 9 invasions sur 11 le 2026-08-20. Un decodage strict rejetait le worldstate
   entier. `rawReward.UnmarshalJSON` tolere les deux formes.

   **Noms d'objets DE** : le chemin interne ne ressemble pas toujours au nom affiche
   (`EnergyComponent` = Fieldron, `ChemComponent` = Detonite Injector, `BioComponent` =
   Mutagen Mass, `UtilityUnlockerBlueprint` = Exilus Adapter Blueprint,
   `InfestedAladCoordinate` = Nav Coordinate, `GrineerCombatKnife*` = Sheev). `humanise`
   seul rendait ces invasions invisibles en repli (6 sur 10 le 2026-11-29). La table
   `itemNames` (`tables.go`, valeurs de `languages.json` WFCD) les corrige. Le repli decode
   aussi les tempetes du Vide (`VoidStorms`) et normalise « Baro'Ki Teel » en « Baro Ki'Teer ».

   **Temporisation de la source primaire** (`primary_recheck_minutes`, 10 par defaut) : une
   fois en repli, on cesse d'interroger warframestat a chaque cycle. Mesure du 2026-08-21 :
   elle n'a ete exploitable que **18 minutes sur 14 heures** (2,2 %), et le bot fissures lui
   demandait quand meme son etat 1 440 fois par jour pour une reponse connue d'avance. Le
   retour sur la primaire reste **immediat** des qu'elle repart : la temporisation est effacee,
   pas attendue.
9. **Watchdog**: 13 sondes (fraicheur, joignabilite, schema, cecite croisee, planning
   arbitrage, table des nodes, webhooks revoques, bots arretes, orchestrateur muet, derive
   d'horloge). Annonce les **transitions**, pas les etats : une panne = un message a
   l'ouverture, un a la fermeture. Confirmation sur N cycles avant d'alerter (anti-clignotement).
   Toutes les transitions d'un cycle tiennent dans un seul message.
   **`broadcast: true`** : un resume d'une ligne dans tous les salons distincts, le rapport
   complet (detail de sonde, consequence, duree, ID d'erreur) reserve au salon de
   `WATCHDOG_WEBHOOK_URL`. Diffusion dedupliquee par `channel_id` (plusieurs webhooks vers un
   meme salon = un seul message).

   Ce reglage a fait un aller-retour le 2026-08-21 : coupe parce que le watchdog produisait
   **8 alertes en 19 heures**, toutes causees par les deux sondes de source primaire ; remis
   apres leur requalification, le meme historique donnant alors **zero alerte**. Ce qui rend
   une alerte insupportable, c'est qu'elle soit fausse, pas qu'elle soit large.
10. **Journal structure** (`warframe-log/`) : chaque bot ecrit une ligne JSON par
   evenement dans `logs/<bot>-YYYY-MM-DD.jsonl`, en plus du flux systemd. **Chaque
   erreur porte un identifiant** (`ERR-3F9A2C`) imprime a la fois dans le journal et
   dans le message Discord : on part de l'alerte, on grep l'identifiant, on a le
   contexte. Retention **60 jours** (`log_retention_days`) **et plafond de taille** :
   50 Mo pour tout `logs/` (`log_max_total_mb`, les plus anciens partent d'abord, jamais
   les fichiers du jour), 5 Mo par fichier du jour et par bot (au-dela, une ligne
   l'annonce, la suite ne va plus que dans journalctl). Purge au demarrage, au
   changement de jour et toutes les heures.
   Le `log.Printf` existant est capture et structure automatiquement — aucun appel
   n'a eu a etre reecrit ; le niveau est deduit du pictogramme (`❌` / `⚠️`).
11. **Verification des remontees d'etat** : chaque bot publie `logs/health-<bot>.json`
   (source utilisee, degradation, dernier succes, derniere erreur + son ID, echecs
   consecutifs, livraisons). Le watchdog les relit et **confronte ses conclusions aux
   faits** avant d'alerter.

   Ne du defaut du 2026-08-21 : le watchdog a annonce « les bots ne voient plus les
   nouveaux contenus » pendant 5 h 18, alors que six notifications etaient parties via
   le repli. Il raisonnait sur l'etat des **sources** en croyant decrire l'etat du
   **service**.

   **Regle** : les deux sondes qui ne mesurent que la source primaire
   (`worldstate-freshness`, `warframestat-content`) sont requalifiees selon les faits.

   | Realite mesuree | Verdict |
   |---|---|
   | repli debout + **tous** les bots alimentes | ✅ **aucune alerte** — le service est intact, il n'y a pas d'incident |
   | repli debout, un bot en echec | 🟠 degrade, sans affirmer que tout va bien |
   | repli mort | 🔴 panne — le verdict d'origine est exact |
   | etat de sante vieux de plus de 30 min | ne vaut pas preuve de bonne sante |

   Le cas « aucune alerte » n'est pas de la complaisance : sans lui, warframestat dans
   son regime du 2026-08-21 (fige des heures, frais 10 minutes, en boucle) produisait
   une alerte et un retablissement **toutes les six heures** pour quelque chose que
   l'utilisateur ne subit pas. Le detail reste dans le journal et dans
   `health-<bot>.json`.
12. **Duplicate Prevention** : registres `seen_*.json` dates (`wflog.Seen`,
   `warframe-log/seen.go`), `{"id": "date d'annonce"}`. A chaque cycle reussi, un id
   est oublie quand son annonce depasse la garde (fissures 7 j, invasions 30 j,
   hotfix 90 j) **et** qu'il n'est plus dans le flux de l'API : un contenu encore en
   ligne n'est jamais oublie, sinon il serait annonce deux fois. L'ancien format
   `{"id": true}` est relu sans perte et converti au demarrage. Ecriture atomique
   (fichier temporaire + renommage) : un arret brutal ne laisse plus de JSON tronque,
   qui vidait le registre et faisait tout re-annoncer. Rien n'etait purge avant le
   2026-11-29 (`seen_fissures.json` : 4 551 entrees). Arbitrage (7 j), Baro, sortie,
   archon et reset etaient deja bornes.

13. **Weekly bot** (`weekly-bot/`) : source officielle DE d'abord, warframestat en repli
   (ordre inverse des autres bots : seule DE donne les identifiants, donc les textes
   francais de `calendar_fr.json`). Une semaine n'est annoncee que si elle couvre
   l'instant present, donc un worldstate fige ne produit rien.
   **Acrithis** n'est dans aucune API : le stock vient de la page communautaire
   `wiki.warframe.com/w/Acrithis/Current_Offerings`, relevee a la main par les joueurs.
   Le bot attend un releve date de la semaine, et n'accepte que les 15 objets de
   `acrithisPool` (page modifiable par n'importe qui). Mise en page en « composants v2 »
   (`with_components=true`, drapeau `1<<15`) : le webhook n'a besoin d'aucun bot. Les
   cartes sont dessinees par `card.go` ; icones (`icons/`) et police (`fonts/`) sont
   embarquees. Une icone absente laisse sa case vide, avec le nom ecrit dessous.
   **Pings** : `ping_roles` par module, `loot_roles` par objet (`loot.go` ; cle = nom de
   l'icone, ou `module:cle`). `weekly-bot -loots` liste les cles. Une nouvelle recompense
   du calendrier s'ajoute dans `calendar_fr.json` (texte + `icon`).

### Discord Integration
- **Webhook Format**: Rich embeds with feature-specific colors and styling
- **Content Types**: Archon Hunt (orange), Hotfixes (red), Invasions (purple)
- **Role Pings**: Configurable role pings for invasion rewards
- **Multiple Webhooks**: Support for reward-specific webhooks
- **Timestamps**: Discord relative timestamps for dynamic countdowns
- **Boss Avatars**: Dynamic bot avatar based on current Archon Hunt boss
- **Crystal Display**: Boss-specific crystal images and names

### Archon Hunt Features
- **Weekly Schedule**: One recap per hunt, posted at the first hourly check after the
  Monday 00:00 UTC reset. State `last_archon_day.json` = `{"last_hunt_id": ...}` (the
  former `last_archon_day` format is migrated without reposting)
- **Boss Detection**: Boreal, Nira, and Amar support with specific avatars and crystals
- **Mission List**: Displays all three missions with type and special requirements
- **French Localization**: French text in embeds for consistency

### Invasion Features
- **Reward Filtering**: Only notifies for valuable rewards (Fieldron, Catalysts, Wraith weapons, etc.).
  Nav Coordinates and Sheev parts are matched on item names (`valuableItemKeywords`): the
  API's `rewardTypes` category is too coarse for them, so their roles could never fire
- **Role Mapping**: Configurable role IDs for each reward type
- **Webhook Routing**: Optional specific webhooks per reward type
- **Progress Display**: Visual progress bar showing invasion completion

### Performance Features
- **Memory Efficient**: Circular log buffer, in-memory tracking
- **Graceful Shutdown**: Context cancellation on SIGINT/SIGTERM
- **Real-time Interface**: Terminal UI with live status updates every 5 seconds
- **HTTP Optimizations**: User-Agent headers, proper timeouts, connection reuse
- **Smart Polling**: 5-minute default interval suitable for content update frequency

## File Structure
```
├── orchestrator/             - Orchestrator bot manager
│   ├── main.go              - Orchestrator entry point
│   ├── orchestrator.exe     - Windows binary
│   └── orchestrator         - Linux binary
├── archon-hunt-bot/         - Archon Hunt monitoring bot
│   ├── main.go
│   ├── archon.go
│   └── archon-hunt-bot.exe
├── hotfix-bot/              - Hotfix monitoring bot
│   ├── main.go
│   ├── hotfix.go
│   └── hotfix-bot.exe
├── invasion-bot/            - Invasion monitoring bot
│   ├── main.go
│   ├── invasion.go
│   └── invasion-bot.exe
├── fissures-bot/            - Fissures/Steel Path monitoring bot
│   ├── main.go
│   ├── fissures.go
│   └── fissures-bot.exe
├── voidtrader-bot/          - Baro Ki'Teer arrival bot
│   ├── main.go
│   ├── voidtrader.go        - Visit window, inventory rendering
│   └── voidtrader-bot.exe
├── reset-bot/               - Weekly reset digest bot
│   ├── main.go
│   ├── reset.go             - Four sources merged into one digest
│   └── reset-bot.exe
├── weekly-bot/              - Circuit, calendrier 1999, Acrithis
│   ├── main.go              - Boucle, etat, envoi multipart
│   ├── sources.go           - DE, warframestat, wiki
│   ├── render.go            - Mise en page Discord (composants v2)
│   ├── card.go              - Dessin des cartes (Circuit, stock, recompenses)
│   ├── calendar_fr.json     - Textes francais du calendrier (embarque)
│   └── icons/               - Icones du jeu en 256 px (embarquees)
├── sortie-bot/              - Daily sortie bot
│   ├── main.go
│   ├── sortie.go
│   └── sortie-bot.exe
├── arbitration-bot/         - Arbitration monitoring bot
│   ├── main.go
│   ├── arbitration.go       - Schedule resolution, notification decision, embeds
│   ├── tiers.go             - Node tier lists (S/A/B/C/D) and tier lookup
│   ├── arbitration_schedule.txt - Cached browse.wf schedule (auto-generated)
│   ├── sol_nodes.json       - Cached WFCD node table (auto-generated)
│   └── arbitration-bot.exe
├── warframe-log/            - Module partage: journal structure + sante des bots
│   ├── log.go               - JSONL par jour, ID d'erreur, retention 60 j, plafond 50 Mo
│   ├── health.go            - Etat publie par bot, relu par le watchdog
│   └── seen.go              - Registre de dedup date (seen_*.json), purge par anciennete
├── logs/                    - Journaux et etats de sante (auto-genere, purge 60 j)
├── warframe-worldstate/     - Module partage (bibliotheque, pas un binaire)
│   ├── client.go            - Choix de source + mesure de fraicheur
│   ├── raw.go               - Structures brutes de Digital Extremes
│   ├── tables.go            - solNodes, missionTypes, sortieData, factions
│   ├── convert.go           - Traduction vers la forme warframestat
│   └── live_test.go         - Test reseau, `go test -run TestLive -live`
├── watchdog-bot/            - Surveillance des sources et des canaux
│   ├── main.go              - Config, boucle, etat persiste
│   ├── probes.go            - Les 13 sondes de panne
│   ├── incident.go          - Machine a etats incident/retabli
│   ├── broadcast.go         - Diffusion multi-salons (dedup par channel_id)
│   ├── watchdog_state.json  - Incidents en cours (auto-genere)
│   └── watchdog-bot.exe
├── orchestrator-status.json - Etat des bots publie par l'orchestrateur (auto-genere)
├── _legacy/                 - Dead pre-orchestrator monolith, kept for reference
├── .env                     - Root environment variables (SINGLE source, no copies)
├── .env.example             - Environment variables template
├── deploy.sh                - Deployment script (backup, stop, upload, journal, chown, start, verify)
├── systemd/                 - Journal systemd du bot (namespace warframe, 60 Mo), installe par deploy.sh
├── config.json              - Root config, all roles/filters (SINGLE source, no copies)
├── config.json.example      - Configuration template
├── orchestrator-config.json - Orchestrator-specific config (intervals, enabled bots)
├── orchestrator-config.json.example - Orchestrator config template
└── CLAUDE.md                - This documentation
```

## Deployment Notes
### VPS Deployment (Hostinger/Linux)
**Directory Structure:**
- Working directory: `/opt/warframe-news-bot/`
- Orchestrator binary: `/opt/warframe-news-bot/orchestrator/orchestrator`
- Bot directories: `/opt/warframe-news-bot/{archon-hunt-bot,hotfix-bot,invasion-bot,fissures-bot,arbitration-bot}/`
- Each bot folder needs: its binary only (plus the `seen_*.json` it generates)
- Root needs: `.env`, `config.json`, `orchestrator-config.json` — the single source for every bot

**Deployment: use `./deploy.sh`**

```bash
./deploy.sh              # checks + tests + Linux build + deploy
./deploy.sh --dry-run    # prints every step, touches nothing on the VPS
./deploy.sh --skip-tests # deploy without re-running the test suite
./deploy.sh --skip-build # reuse the Linux binaries already built
```

The script performs, in order: pre-flight checks, tests, cross-build, backup,
stop, upload, journal namespace install (`systemd/`), ownership/cleanup, start,
verify (bots + disk budget) — with automatic rollback from the backup if the
service does not come back up. The rollback also removes the journal drop-in:
the bot then logs to the system journal until the next successful deploy.

It refuses to deploy when any of these is true, because each has already broken
production once:

| Guard | Why |
|---|---|
| `config.json` / `orchestrator-config.json` not valid JSON | a parse error takes every bot down at restart |
| `.env` still contains `YOUR_` | placeholder webhooks = silent bots |
| `binary_path` is not the remote absolute path | `exec` resolves a relative path against `cmd.Dir`, so each bot is looked for inside its own directory twice |
| a binary is not `ELF 64-bit` | `build.sh` run from Windows produces **Windows** binaries with no extension, overwriting the Linux ones |

Two things the script always does on the server:

- **stops the service before uploading** — Linux refuses to overwrite a running
  executable (`ETXTBSY`)
- **`chown -R warframe:warframe`, never root** — `scp` keeps the owner of an
  existing file but not of a new one, and the service runs as `User=warframe`;
  a root-owned bot directory means the bot cannot write its own state files.
  The script aborts if anything is left owned by another user.

It also deletes any `.env` / `config.json` that reappears in a bot subdirectory.

Note: `build.sh` / `build.bat` build for the **host** platform (local testing).
They are not a deployment path — use `deploy.sh`.

**Systemd Service Setup:**
- Service file: `/etc/systemd/system/warframe-orchestrator.service`
- ExecStart: `/opt/warframe-news-bot/orchestrator/orchestrator`
- WorkingDirectory: `/opt/warframe-news-bot/`
- Security: `ProtectHome=yes`, `ProtectSystem=strict`

### Log Management
**Budget disque du bot sur le VPS : 125 Mo au total, impose (2026-11-29).**

| Quoi | Plafond | Mecanisme |
|---|---|---|
| journal systemd du bot | 60 Mo, 14 j | namespace journald `warframe` (`systemd/journald@warframe.conf`) |
| journaux JSONL `logs/` | 50 Mo, 60 j | `log_max_total_mb`, `log_retention_days` (`warframe-log`) |
| registres `seen_*.json` | < 1 Mo | purge par anciennete (`wflog.Seen`) |

Le bot ecrit dans **son propre journal systemd** (drop-in `LogNamespace=warframe`,
installe par `deploy.sh`) : le journal systeme du VPS est partage avec d'autres
services, dont la retention ne change pas.

- Voir les logs : `journalctl --namespace=warframe -u warframe-orchestrator -f`
- Sans `--namespace`, `journalctl -u warframe-orchestrator` ne montre plus que
  les logs d'avant le 2026-11-29
- Taille : `journalctl --namespace=warframe --disk-usage` et
  `du -sh /opt/warframe-news-bot/logs`

### Configuration Setup
1. Copy `.env.example` to `.env` and set all 5 webhook URLs
2. Copy `config.json.example` to `config.json` and configure all roles/webhooks
3. Copy `orchestrator-config.json.example` to `orchestrator-config.json` and set intervals
4. Update `orchestrator-config.json` with correct `binary_path` for deployment environment
5. Test locally with `orchestrator\orchestrator.exe` before VPS deployment

**There is exactly one `.env` and one `config.json`, both at the root.** Never
place copies in the bot subdirectories: a bot's own `loadEnvFile()` would
overwrite the environment the orchestrator handed it (this is what silently
broke the archon and hotfix webhooks). A bot logs a warning if it finds one.

Intervals and `*_enabled` belong in `orchestrator-config.json`, never in `.env`:
the orchestrator does not forward `ARCHON_POLL_INTERVAL_HOURS`, so a value left
in `.env` would reach the archon bot directly (24 = recap up to a day late).

## Depot git (public)
Depot **public** : `github.com/mat8950/Bot-WF-News`. Aucun secret ne doit y entrer.

- `.gitignore` exclut : `.env`, `config.json`, `orchestrator-config.json`, les
  `*-config.json` propres a un bot, tous les binaires, l'etat (`seen_*.json`,
  `last_archon_day.json`, `watchdog_state.json`, `orchestrator-status.json`),
  `logs/`, les caches telecharges (`sol_nodes.json`, `mission_types.json`,
  `sortie_data.json`, `arbitration_schedule.txt`)
- Seuls les modeles `*.example` sont versionnes : placeholders `YOUR_...` et IDs
  de roles vides
- Les tests utilisent des IDs de roles fictifs (`100000000000000001`), jamais
  ceux du serveur Discord
- Avant chaque commit, ceci doit etre vide :
  `git diff --cached | grep -nE 'discord(app)?\.com/api/webhooks/[0-9]{15,}/|[0-9]{17,20}' | grep -v 100000000000000001`
  (les tests utilisent des webhooks fictifs du type `webhooks/1/aaa`, ignores par ce motif)

## Content Monitoring Strategy
- **Archon Hunt**: Weekly Monday recap with boss-specific styling and crystal info
- **Hotfixes**: Real-time hotfix detection with direct links and images
- **Invasions**: Valuable reward monitoring with role-based notifications and progress tracking
- **Arbitration**: Tier-based — pings only for S/A nodes (~1 per 11.6h), silent embeds otherwise depending on `quiet_mode`
- **Smart Filtering**: Only notifies for genuinely valuable content to avoid spam
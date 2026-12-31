#!/usr/bin/env bash
#
# Deploiement du bot Warframe vers le VPS.
#
#   save > stop service > scp > chown/chmod (jamais root) > start service
#
# Usage:
#   ./deploy.sh              build + tests + deploiement complet
#   ./deploy.sh --dry-run    montre tout, ne touche pas au VPS
#   ./deploy.sh --skip-tests deploie sans relancer la suite de tests
#   ./deploy.sh --skip-build reutilise les binaires Linux deja presents
#
# Variables d'environnement (avec leurs valeurs par defaut) :
#   WF_HOST=HostingerVPS              alias SSH
#   WF_REMOTE_DIR=/opt/warframe-news-bot
#   WF_SERVICE=warframe-orchestrator
#   WF_RUN_USER=warframe              utilisateur systemd (User= dans l'unite)
#   WF_BACKUP_DIR=/root
#   WF_KEEP_BACKUPS=5
#
# Journal : le service ecrit dans son propre journal systemd (namespace
# « warframe », plafonne a 60 Mo), installe a chaque deploiement depuis
# systemd/. Lecture : journalctl --namespace=warframe -u warframe-orchestrator -f

set -euo pipefail

HOST="${WF_HOST:-HostingerVPS}"
REMOTE_DIR="${WF_REMOTE_DIR:-/opt/warframe-news-bot}"
SERVICE="${WF_SERVICE:-warframe-orchestrator}"
RUN_USER="${WF_RUN_USER:-warframe}"
BACKUP_DIR="${WF_BACKUP_DIR:-/root}"
KEEP_BACKUPS="${WF_KEEP_BACKUPS:-5}"

BOTS=(orchestrator archon-hunt-bot hotfix-bot invasion-bot fissures-bot arbitration-bot voidtrader-bot sortie-bot reset-bot weekly-bot watchdog-bot)
CONFIGS=(.env config.json orchestrator-config.json)

# Namespace journald du service. Fige : le nom figure aussi dans
# systemd/journald@warframe.conf et systemd/journal-namespace.conf.
LOG_NS=warframe
JOURNALD_CONF="systemd/journald@$LOG_NS.conf"
JOURNAL_DROPIN="systemd/journal-namespace.conf"
DROPIN_DIR="/etc/systemd/system/$SERVICE.service.d"

DRY_RUN=0
SKIP_TESTS=0
SKIP_BUILD=0

for arg in "$@"; do
  case "$arg" in
    --dry-run)    DRY_RUN=1 ;;
    --skip-tests) SKIP_TESTS=1 ;;
    --skip-build) SKIP_BUILD=1 ;;
    -h|--help)    sed -n '2,25p' "$0"; exit 0 ;;
    *) echo "Option inconnue: $arg (voir --help)" >&2; exit 2 ;;
  esac
done

cd "$(dirname "$0")"

step() { printf '\n\033[1m==> %s\033[0m\n' "$*"; }
ok()   { printf '    \033[32mOK\033[0m %s\n' "$*"; }
warn() { printf '    \033[33m!!\033[0m %s\n' "$*"; }
die()  { printf '\n\033[31mECHEC:\033[0m %s\n' "$*" >&2; exit 1; }

remote() {
  if [ "$DRY_RUN" = 1 ]; then
    printf '    [dry-run] ssh %s %s\n' "$HOST" "$1"
    return 0
  fi
  ssh -o BatchMode=yes "$HOST" "$1"
}

# ---------------------------------------------------------------- 0. controles
step "Controles avant deploiement"

command -v ssh >/dev/null || die "ssh introuvable"
command -v scp >/dev/null || die "scp introuvable"
command -v go  >/dev/null || die "go introuvable"

# Une config invalide mettrait la prod par terre au redemarrage.
for cfg in config.json orchestrator-config.json; do
  python -c "import json,io,sys; json.load(io.open(sys.argv[1],encoding='utf-8'))" "$cfg" \
    || die "$cfg n'est pas un JSON valide"
  ok "$cfg valide"
done

# Des placeholders qui partent en prod = bots muets ou en boucle de crash.
# Les lignes commentees ne comptent pas : un placeholder desactive est inerte.
if grep -v '^[[:space:]]*#' .env | grep -q 'YOUR_'; then
  grep -vn '^[[:space:]]*#' .env | grep 'YOUR_' | sed 's/=.*/=.../' >&2
  die ".env contient encore des placeholders actifs (voir ci-dessus)"
fi
ok ".env sans placeholder"

# Le binary_path doit etre absolu cote serveur : exec resout un chemin relatif
# par rapport a cmd.Dir, et chaque bot serait cherche dans son propre dossier
# deux fois de suite.
BINARY_PATH=$(python -c "import json,io; print(json.load(io.open('orchestrator-config.json',encoding='utf-8')).get('binary_path',''))")
[ "$BINARY_PATH" = "$REMOTE_DIR" ] \
  || die "orchestrator-config.json a binary_path='$BINARY_PATH', attendu '$REMOTE_DIR'"
ok "binary_path=$BINARY_PATH"

for f in "$JOURNALD_CONF" "$JOURNAL_DROPIN"; do
  [ -f "$f" ] || die "$f absent : le plafond du journal ne serait pas installe"
done
ok "config du journal ($JOURNALD_CONF, $JOURNAL_DROPIN)"

if [ "$DRY_RUN" = 0 ]; then
  ssh -o BatchMode=yes -o ConnectTimeout=10 "$HOST" true \
    || die "connexion SSH a $HOST impossible"
  ok "SSH vers $HOST"
fi

# ------------------------------------------------------------------ 1. qualite
if [ "$SKIP_TESTS" = 0 ]; then
  step "Tests"
  for b in "${BOTS[@]}"; do
    ( cd "$b" && go vet ./... && go test ./... >/dev/null ) || die "tests en echec: $b"
    ok "$b"
  done
else
  warn "tests ignores (--skip-tests)"
fi

# -------------------------------------------------------------------- 2. build
if [ "$SKIP_BUILD" = 0 ]; then
  step "Compilation Linux (GOOS=linux GOARCH=amd64)"
  for b in "${BOTS[@]}"; do
    ( cd "$b" && GOOS=linux GOARCH=amd64 go build -o "$b" . ) || die "compilation: $b"
    ok "$b"
  done
else
  warn "compilation ignoree (--skip-build)"
fi

# build.sh lance depuis Windows produit des binaires Windows SANS extension, qui
# ecrasent les binaires Linux du meme nom. Ce controle rend le piege impossible.
step "Verification du format des binaires"
for b in "${BOTS[@]}"; do
  [ -f "$b/$b" ] || die "$b/$b absent (lancer sans --skip-build)"
  if command -v file >/dev/null; then
    file -b "$b/$b" | grep -q '^ELF 64-bit' \
      || die "$b/$b n'est pas un ELF Linux: $(file -b "$b/$b" | cut -c1-60)"
  else
    head -c 4 "$b/$b" | grep -q 'ELF' || die "$b/$b n'est pas un ELF Linux"
  fi
  ok "$b ELF 64-bit"
done

# ---------------------------------------------------------------- 3. sauvegarde
step "Sauvegarde de la prod"
STAMP=$(date +%Y%m%d-%H%M%S)
BACKUP="$BACKUP_DIR/warframe-backup-$STAMP.tar.gz"

# tar sort en code 1 quand un fichier change pendant la lecture: les bots
# ecrivent leur etat (seen_*.json, watchdog_state.json, caches de tables)
# pendant que le service tourne encore. C'est un avertissement, pas une erreur —
# l'archive reste exploitable. Un `set -e` naif prenait ce 1 pour un echec et
# interrompait le deploiement juste avant l'envoi (constate le 2026-08-20).
# Seul un code >= 2 est une vraie erreur de tar.
remote "set -e
  # Les journaux sont exclus: la sauvegarde sert au rollback des binaires et
  # des configs, pas a archiver 60 jours de logs qui la feraient grossir sans
  # fin.
  tar czf '$BACKUP' --exclude='logs' -C \"\$(dirname '$REMOTE_DIR')\" \"\$(basename '$REMOTE_DIR')\" || {
    rc=\$?
    if [ \$rc -ge 2 ]; then
      echo \"ERREUR: tar a echoue (code \$rc)\" >&2
      exit \$rc
    fi
    echo '    (des fichiers ont change pendant la sauvegarde, archive conservee)'
  }
  test -s '$BACKUP' || { echo 'ERREUR: archive vide' >&2; exit 1; }
  ls -lh '$BACKUP' | awk '{print \"    taille: \" \$5}'
  # ne garder que les N plus recentes
  ls -1t '$BACKUP_DIR'/warframe-backup-*.tar.gz 2>/dev/null | tail -n +$((KEEP_BACKUPS+1)) | xargs -r rm -f
"
ok "$BACKUP"

# ------------------------------------------------------------------- 4. arret
# Obligatoire: Linux refuse d'ecrire sur un executable en cours (ETXTBSY).
step "Arret du service"
remote "systemctl stop '$SERVICE'; sleep 2; systemctl is-active '$SERVICE' || true"
ok "$SERVICE arrete"

# ------------------------------------------------------------------ 5. envoi
step "Envoi des fichiers"
remote "mkdir -p $(printf "'$REMOTE_DIR/%s' " "${BOTS[@]}")"

for b in "${BOTS[@]}"; do
  if [ "$DRY_RUN" = 1 ]; then
    printf '    [dry-run] scp %s/%s -> %s:%s/%s/\n' "$b" "$b" "$HOST" "$REMOTE_DIR" "$b"
  else
    scp -q "$b/$b" "$HOST:$REMOTE_DIR/$b/" || die "envoi de $b"
  fi
  ok "$b/$b"
done

if [ "$DRY_RUN" = 1 ]; then
  printf '    [dry-run] scp %s -> %s:%s/\n' "${CONFIGS[*]}" "$HOST" "$REMOTE_DIR"
else
  scp -q "${CONFIGS[@]}" "$HOST:$REMOTE_DIR/" || die "envoi des configs"
fi
ok "${CONFIGS[*]}"

# ------------------------------------------------- 5b. journal systemd du bot
# Le journal systeme du VPS est partage avec d'autres services : le bot ecrit
# dans son propre namespace, plafonne a 60 Mo, pour borner sa part sans toucher
# a la retention des autres. Installe a chaque deploiement (idempotent) et
# pendant l'arret du service, qui ne prend le drop-in qu'a son redemarrage.
step "Journal systemd du bot (namespace $LOG_NS)"
remote "mkdir -p '$DROPIN_DIR'"
if [ "$DRY_RUN" = 1 ]; then
  printf '    [dry-run] scp %s -> %s:/etc/systemd/journald@%s.conf\n' "$JOURNALD_CONF" "$HOST" "$LOG_NS"
  printf '    [dry-run] scp %s -> %s:%s/10-journal-namespace.conf\n' "$JOURNAL_DROPIN" "$HOST" "$DROPIN_DIR"
else
  scp -q "$JOURNALD_CONF" "$HOST:/etc/systemd/journald@$LOG_NS.conf" || die "envoi de $JOURNALD_CONF"
  scp -q "$JOURNAL_DROPIN" "$HOST:$DROPIN_DIR/10-journal-namespace.conf" || die "envoi de $JOURNAL_DROPIN"
fi
# try-restart ne relance le journal du namespace que s'il tourne deja, pour qu'il
# relise son plafond ; au premier deploiement, le service le demarre lui-meme.
remote "set -e
  chmod 644 '/etc/systemd/journald@$LOG_NS.conf' '$DROPIN_DIR/10-journal-namespace.conf'
  systemctl daemon-reload
  systemctl try-restart 'systemd-journald@$LOG_NS.service' \
    || echo '    (journal du namespace non relance : il relira sa config a son prochain demarrage)'
"
ok "plafond 60 Mo, lecture : journalctl --namespace=$LOG_NS -u $SERVICE"

# ------------------------------------------------- 6. droits + nettoyage
# Deux regles non negociables :
#  - aucun fichier ne doit rester a root, le service tourne en User=$RUN_USER
#  - aucun .env / config.json dans un sous-dossier : le loadEnvFile() du bot
#    ecraserait l'environnement herite de l'orchestrateur (c'est ce qui avait
#    casse les webhooks archon et hotfix pendant des mois)
step "Droits et nettoyage des configs parasites"
remote "set -e
  cd '$REMOTE_DIR'

  for b in ${BOTS[*]}; do
    for f in .env config.json; do
      if [ -f \"\$b/\$f\" ]; then
        rm -f \"\$b/\$f\"
        echo \"    parasite supprime: \$b/\$f\"
      fi
    done
  done

  chown -R '$RUN_USER:$RUN_USER' '$REMOTE_DIR'
  chmod 755 '$REMOTE_DIR'
  for b in ${BOTS[*]}; do
    chmod 700 \"\$b\"
    chmod 750 \"\$b/\$b\"
  done
  chmod 600 .env
  chmod 640 config.json orchestrator-config.json

  if find '$REMOTE_DIR' ! -user '$RUN_USER' -print -quit | grep -q .; then
    echo 'ERREUR: des fichiers appartiennent encore a un autre utilisateur' >&2
    find '$REMOTE_DIR' ! -user '$RUN_USER' -ls >&2
    exit 1
  fi
"
ok "tout appartient a $RUN_USER, aucun parasite"

# ---------------------------------------------------------------- 7. demarrage
step "Demarrage du service"
remote "systemctl start '$SERVICE'"

if [ "$DRY_RUN" = 1 ]; then
  printf '\n\033[1mDry-run termine, le VPS n a pas ete modifie.\033[0m\n'
  exit 0
fi

sleep 20

if ! ssh -o BatchMode=yes "$HOST" "systemctl is-active --quiet '$SERVICE'"; then
  warn "le service n'est pas actif, restauration de la sauvegarde"
  # Le rm -rf porte sur une variable : on refuse tout chemin qui ne ressemble
  # pas a un repertoire de deploiement, sous peine d'effacer autre chose.
  case "$REMOTE_DIR" in
    /|/root|/home|/usr|/etc|/var|/opt|"")
      die "REMOTE_DIR='$REMOTE_DIR' trop dangereux pour un rollback automatique, restaurer $BACKUP a la main" ;;
  esac

  # Le drop-in du journal est retire aussi : s'il est la cause de l'echec, la
  # restauration seule ne suffirait pas. Le bot ecrit alors dans le journal
  # systeme jusqu'au prochain deploiement reussi, qui le reinstalle.
  ssh -o BatchMode=yes "$HOST" "set -e
    case '$REMOTE_DIR' in /|/root|/home|/usr|/etc|/var|/opt|'') echo 'chemin refuse' >&2; exit 1 ;; esac
    test -d '$REMOTE_DIR' || { echo 'repertoire cible absent' >&2; exit 1; }
    systemctl stop '$SERVICE' || true
    rm -rf '$REMOTE_DIR'
    tar xzf '$BACKUP' -C \"\$(dirname '$REMOTE_DIR')\"
    chown -R '$RUN_USER:$RUN_USER' '$REMOTE_DIR'
    rm -f '$DROPIN_DIR/10-journal-namespace.conf'
    systemctl daemon-reload
    systemctl start '$SERVICE'
  "
  ssh -o BatchMode=yes "$HOST" "journalctl --namespace='*' -u '$SERVICE' -n 30 --no-pager -o cat" >&2 || true
  warn "journal du bot revenu dans le journal systeme (drop-in retire)"
  die "demarrage impossible, prod restauree depuis $BACKUP"
fi
ok "$SERVICE actif"

# ---------------------------------------------------------------- 8. controle
step "Controle apres demarrage"

# On compte les process enfants plutot que de lire la ligne de statut : celle-ci
# est ecrite avec un \r sans retour ligne, donc journald la garde en tampon et
# n'affiche longtemps que la toute premiere (tous les bots a 🔴).
# Les cles sont derivees du fichier, jamais listees en dur : une liste figee
# devient fausse au bot suivant, et l'alerte de fin de deploiement se met alors
# a crier sur un deploiement parfaitement sain — ce qui apprend a l'ignorer.
EXPECTED=$(python -c "
import json,io
c = json.load(io.open('orchestrator-config.json', encoding='utf-8'))
print(sum(1 for k, v in c.items() if k.endswith('_enabled') and v))
")

RUNNING=$(ssh -o BatchMode=yes "$HOST" \
  "pgrep -c -P \$(systemctl show '$SERVICE' -p MainPID --value) || echo 0")

printf '    bots actifs: %s/%s attendus\n' "$RUNNING" "$EXPECTED"
[ "$RUNNING" = "$EXPECTED" ] || warn "compte inattendu, verifier les logs"

ssh -o BatchMode=yes "$HOST" "
  journalctl --namespace='$LOG_NS' -u '$SERVICE' --since '2 minutes ago' --no-pager -o cat \
    | grep -vE 'ORCHESTRATOR STATUS' \
    | grep -E 'Configuration partagee|Starting .* [Bb]ot|❌|panic|redemarrera' \
    | tail -20
"

# Budget disque du bot (125 Mo) : journal du namespace + journaux JSONL.
ssh -o BatchMode=yes "$HOST" "
  printf '    journal systemd : '; journalctl --namespace='$LOG_NS' --disk-usage 2>/dev/null | grep -oE '[0-9.]+[KMG]' | tail -1
  printf '    journaux JSONL  : '; du -sh '$REMOTE_DIR/logs' 2>/dev/null | cut -f1
" || true

printf '\n\033[32m\033[1mDeploiement termine.\033[0m Sauvegarde: %s\n' "$BACKUP"
printf 'Suivi des logs : ssh %s "journalctl --namespace=%s -u %s -f"\n' "$HOST" "$LOG_NS" "$SERVICE"

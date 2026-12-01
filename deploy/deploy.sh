#!/bin/sh
# Deploys the server to the VPS: sync the source, then build and restart the stack.
# First-time setup (secrets, firewall, nginx, certificate) is described in deploy/README.md.
# Usage: deploy/deploy.sh <ssh-host>      e.g. deploy/deploy.sh ubuntu@51.79.241.141
set -eu
host=${1:?usage: deploy.sh <ssh-host>}
root=$(cd "$(dirname "$0")/.." && pwd)
app=/opt/apps/jamgram

ssh "$host" "test -f $app/.env" || { echo "missing $app/.env - do the first-time setup in deploy/README.md"; exit 1; }
rsync -az --delete --exclude .git --exclude data --exclude deploy "$root"/ "$host":$app/src/
rsync -az "$root"/deploy/docker-compose.yml "$root"/deploy/backup.sh "$root"/deploy/env.example "$host":$app/
ssh "$host" "cd $app && chmod +x backup.sh && sudo chown -R 65532:65532 data/media secrets/fcm.json && docker compose up -d --build && docker compose ps"

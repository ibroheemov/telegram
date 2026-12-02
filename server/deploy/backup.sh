#!/bin/sh
# Nightly backup: a database dump and a copy of the uploaded files, keeping the last 7 days.
# Runs from cron as root (see deploy.sh). These backups live on the same machine; copy them elsewhere too.
set -eu
cd /opt/apps/jamgram
stamp=$(date +%Y%m%d-%H%M)
mkdir -p backups
docker compose exec -T db pg_dump -U jamgram -d jamgram --clean --if-exists | gzip > "backups/db-$stamp.sql.gz"
tar -czf "backups/media-$stamp.tar.gz" -C data media
find backups -type f -mtime +7 -delete

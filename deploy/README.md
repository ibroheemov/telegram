# Deploying to the VPS

The VPS already hosts other sites behind a host nginx on 80/443, so Jamgram runs in Docker on `127.0.0.1:8090`
and gets its own nginx site (`jamgram.opketme.uz`) with a certbot certificate. Nothing else on the machine is touched.

Layout on the server, `/opt/apps/jamgram`: `docker-compose.yml`, `.env` (chmod 600), `secrets/fcm.json`,
`src/` (synced by `deploy.sh`), `data/media` (uploads), `backups/`.

## First-time setup

1. DNS: an A record `jamgram.opketme.uz` -> the VPS IP.
2. `sudo mkdir -p /opt/apps/jamgram/{data/media,secrets,backups}` and give your user ownership.
3. Create `.env` from `env.example`; fill `DB_PASSWORD`, `JWT_SECRET`, `TURN_SECRET` with `openssl rand -hex 24`.
4. Copy the Firebase service-account key to `secrets/fcm.json` (chmod 600).
5. Firewall: `sudo ufw allow 3478/udp` and `sudo ufw allow 49160:49200/udp` (call audio relay).
6. nginx: copy `nginx-jamgram-map.conf` to `/etc/nginx/conf.d/jamgram-map.conf` and `nginx-jamgram.conf` to
   `/etc/nginx/sites-available/jamgram.opketme.uz`, link it into `sites-enabled`, `sudo nginx -t && sudo systemctl reload nginx`,
   then `sudo certbot --nginx -d jamgram.opketme.uz --redirect`.
7. `deploy/deploy.sh ubuntu@<ip>`.
8. Nightly backup: `echo '30 3 * * * root /opt/apps/jamgram/backup.sh' | sudo tee /etc/cron.d/jamgram-backup`.

## Updating

`deploy/deploy.sh ubuntu@<ip>` syncs the source and rebuilds; database migrations run on start.

## Mail

Until `SMTP_*` is set, `ALLOW_LOG_MAILER=true` keeps login codes in the server log (`docker compose logs api`).
Set the SMTP variables and remove that line to send real emails.

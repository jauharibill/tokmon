# tokmon.bill.web.id

Landing page for tokmon. It is static HTML and CSS plus one small script (`copy.js`, the Copy buttons on code blocks), with no build tool.

- `sh site/build.sh` assembles `site/dist/` (gitignored). It takes the page from
  `site/` and `docs/install.md` → `/install.md`, `docs/MCP.md` → `/mcp.md`, and the
  screenshots from `docs/screenshots/` (converted to lossless WebP; needs `cwebp`). Those
  files have one source each, in `docs/`.
- The hero is a CSS-only animation (no JS involved): the window rises in, then
  crossfades Overview → Calls → Charts → Breakdown every 4 s, synced with the tab strip.
  It is turned off under `prefers-reduced-motion`.
- `install.md` is written for AI agents: "Read https://tokmon.bill.web.id/install.md
  and install tokmon". If install steps or commands change, update it there and redeploy.
- The page only makes claims found in the README or the code. Screenshots are demo data
  (`internal/demo`). Fonts are IBM Plex (OFL, `fonts/OFL-IBM-Plex.txt`).
- `assets/og-image.png` (1200×630) is the top of `docs/screenshots/overview.png`.

## Production

- Hosted on the owner's VPS (nginx), root `/var/www/tokmon` (root:root, files 644).
- nginx vhost: `/etc/nginx/sites-available/tokmon.bill.web.id`.
  - CSP `script-src 'self'` (needed for `copy.js`).
  - `.md` is served as `text/markdown; charset=utf-8` and `llms.txt` as `text/plain`.
- HTTPS: certbot (nginx plugin), issued 12 December 2026, valid until 12 March 2027,
  renews automatically. HTTP returns 301 to HTTPS.
- `site/nginx.conf` is the initial HTTP config. Certbot added the TLS block in
  production, so never overwrite the production vhost with this file.

Update the content:
1. `sh site/build.sh`.
2. copy `site/dist/.` to a unique temp folder on the server.
3. `sudo rsync -a --delete --exclude /deb /tmp/tokmon-deploy-<ts>/ /var/www/tokmon/`.
   Keep backups in `/var/backups/tokmon/`.

The apt repository lives at `/var/www/tokmon/deb` and is published separately
(`rsync -az --delete dist/apt/ …:/tmp/tokmon-apt-<ts>/`, then `sudo rsync -a
--delete` into `/var/www/tokmon/deb/`). Always pass `--exclude /deb` when
deploying the site or the apt repository is deleted.

Content changes don't need an nginx reload.

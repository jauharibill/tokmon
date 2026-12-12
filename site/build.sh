#!/bin/sh
# Assemble the site into site/dist from site/ and docs/ (the guides and screenshots
# stay single-sourced in docs/). Usage: sh site/build.sh
set -eu
cd "$(dirname "$0")/.."
rm -rf site/dist
mkdir -p site/dist/assets site/dist/fonts
cp site/index.html site/styles.css site/favicon.svg site/robots.txt site/sitemap.xml site/llms.txt site/dist/
cp site/fonts/* site/dist/fonts/
cp site/assets/og-image.png site/dist/assets/
cp docs/screenshots/overview.png docs/screenshots/charts.png docs/screenshots/calls.png \
   docs/screenshots/breakdown.png docs/screenshots/menu.png docs/screenshots/export-30d.png site/dist/assets/
cp docs/install.md site/dist/install.md
cp docs/MCP.md site/dist/mcp.md
if grep -n '—' site/dist/index.html; then echo "em dash in index.html" >&2; exit 1; fi
( cd site/dist && find . -type f | sort )

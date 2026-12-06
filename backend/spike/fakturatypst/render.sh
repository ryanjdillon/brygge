#!/usr/bin/env bash
# Render the BRY-738 spike samples: Typst PDFs, then PNG previews.
# Usage: backend/spike/fakturatypst/render.sh OUTDIR
# Needs: nix (typst, inter and poppler-utils come from the flake's nixpkgs).
set -euo pipefail
out=${1:?usage: render.sh OUTDIR}
repo=$(cd "$(dirname "$0")/../../.." && pwd)
pkgs="(builtins.getFlake \"$repo\").inputs.nixpkgs.legacyPackages.\${builtins.currentSystem}"
typst=$(nix build --no-link --print-out-paths --impure --expr "$pkgs.typst")/bin/typst
inter=$(nix build --no-link --print-out-paths --impure --expr "$pkgs.inter")
fonts=$(mktemp -d)
trap 'rm -rf "$fonts"' EXIT
ln -s "$inter/share/fonts/truetype/Inter.ttc" "$fonts/"
mkdir -p "$out"
nix develop "$repo" --command bash -c "cd '$repo/backend' && TYPST='$typst' FONTS='$fonts' go run ./spike/fakturabefore '$out/before-a-one-line.pdf' && TYPST='$typst' FONTS='$fonts' go run ./spike/fakturatypst '$out'"
nix shell nixpkgs#poppler-utils --command bash -c "cd '$out' && for f in *.pdf; do pdftoppm -png -r 100 \"\$f\" \"\${f%.pdf}\"; done"

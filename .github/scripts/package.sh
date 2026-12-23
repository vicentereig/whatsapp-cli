#!/usr/bin/env bash
set -euo pipefail

binary=$1
# Keep the original archive member usable on its own by existing installers.
ln "dist/$binary" dist/whatsapp
ln -s whatsapp dist/whatsapp-cli
tar -C dist -czf "dist/$binary.tar.gz" "$binary" whatsapp whatsapp-cli
rm "dist/$binary" dist/whatsapp dist/whatsapp-cli

# Test the extracted commands on native runners and Linux ARM under QEMU.
smoke=$(mktemp -d)
trap 'rm -rf "$smoke"' EXIT
tar -xzf "dist/$binary.tar.gz" -C "$smoke"
runner=""
case "$binary" in
  *-linux-arm64) runner=qemu-aarch64 ;;
  *-darwin-amd64) exit 0 ;; # cross-compiled on Apple Silicon
esac
for command in whatsapp whatsapp-cli; do
  $runner "$smoke/$command" version | grep -F "\"version\":\"$GITHUB_REF_NAME\""
done

#!/usr/bin/env bash
set -euo pipefail

install -D -m 0755 dist/cardputer-orca-bot "$STAGE$INSTALL_PREFIX/bin/cardputer-orca-bot"
install -D -m 0644 assets/icon.png "$STAGE$INSTALL_PREFIX/share/images/cardputer-orca-bot.png"
install -D -m 0644 packaging/cardputer-orca-bot.desktop "$STAGE$INSTALL_PREFIX/applications/cardputer-orca-bot.desktop"

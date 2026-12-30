#!/usr/bin/env bash
# Build and run the Android app, re-applying app.config.ts to android/ first.
#
# Mirrors scripts/ios-run.sh: `expo run:android` skips prebuild when android/
# already exists, which would freeze package name, app display name, icons,
# and config plugin changes from app.config.ts.
set -euo pipefail

pnpm exec expo prebuild -p android --no-install
exec pnpm exec expo run:android "$@"

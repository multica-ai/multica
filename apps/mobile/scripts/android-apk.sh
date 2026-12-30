#!/usr/bin/env bash
# Build a standalone Android release APK via Expo prebuild + Gradle.
#
# Produces: android/app/build/outputs/apk/release/app-release.apk
set -euo pipefail

pnpm exec expo prebuild -p android --no-install
(cd android && ./gradlew assembleRelease)

APK_PATH="android/app/build/outputs/apk/release/app-release.apk"
if [ -f "$APK_PATH" ]; then
  echo ""
  echo "Release APK built successfully: apps/mobile/$APK_PATH"
fi

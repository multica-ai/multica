# Multica web shell for iOS

This is a small iPhone app. It shows the Multica web app in full screen.
It does not replace `apps/mobile`.
Use it in the meantime, until the full iOS app is ready.

## Build

You need Xcode and XcodeGen (`brew install xcodegen`).

```bash
cd apps/ios-web-shell
xcodegen generate
open MulticaWeb.xcodeproj
```

In Xcode, select your team. Then run the app on your iPhone.

## Use a self-hosted server

Set the sign-in address of your server. Use HTTPS.

```bash
xcodebuild -project MulticaWeb.xcodeproj -scheme MulticaWeb \
  -destination 'generic/platform=iOS' -allowProvisioningUpdates \
  DEVELOPMENT_TEAM=<your team id> \
  MULTICA_BUNDLE_ID=<your bundle id> \
  MULTICA_SERVER_URL=https://multica.example.com/login build
```

## What the app does

- It keeps you signed in.
- It supports the swipe-back gesture.
- It stops the automatic zoom on text fields.
- It paints the screen edges in the color of the page.
- It shows web alerts and confirmations as iOS dialogs.
- It opens external links in Safari.
- It sends downloads to the share sheet.
- It shows a "Try again" screen when the server does not answer.

## Limits

- No push notifications.
- No offline mode.
- Google sign-in does not work in embedded web views. Use the email code.

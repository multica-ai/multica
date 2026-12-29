# electron-builder includes this file in the Windows installer and runs
# customInstall as the last install step, just before it reopens the app.
!macro customInstall
  # Desktop runs the installer visibly when it updates on quit. Do not reopen an
  # app the user just closed; "Restart now" passes --force-run.
  ${if} ${isUpdated}
  ${andIfNot} ${isForceRun}
    !insertmacro quitSuccess
  ${endIf}
!macroend

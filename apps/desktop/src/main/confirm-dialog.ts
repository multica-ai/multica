/**
 * Buttons for a native confirmation that defaults to Cancel. Windows users
 * expect the confirming button first, so the order differs by platform:
 * compare the response with `cancelId`, never with a fixed index.
 */
export function confirmationButtons(
  confirm: string,
  cancel: string,
  platform: NodeJS.Platform = process.platform,
) {
  const cancelId = platform === "win32" ? 1 : 0;
  return {
    buttons: cancelId === 1 ? [confirm, cancel] : [cancel, confirm],
    defaultId: cancelId,
    cancelId,
    noLink: true,
  };
}

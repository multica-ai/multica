import type { QueryClient } from "@tanstack/react-query";
import { clearClientSessionData, defaultStorage } from "@multica/core/platform";
import type {
  ServerSelection,
  ServerSelectResult,
} from "../../../shared/server-connection";
import { tearDownOnLogout } from "./session-teardown";
import { sessionTeardown } from "./session-teardown-steps";

/**
 * Points Desktop at another server. The session ends first, as it does on an
 * explicit logout: the stored token names no server, so one left behind would
 * be sent to the new server after the reload. The daemon steps are awaited
 * because they act on the profile of the server being left.
 */
export async function switchServer(
  selection: ServerSelection,
  queryClient: QueryClient,
  reload: () => void = () => window.location.reload(),
): Promise<ServerSelectResult> {
  clearClientSessionData(queryClient);
  defaultStorage.removeItem("multica_token");
  await tearDownOnLogout(sessionTeardown);
  const result = await window.desktopAPI.selectServer(selection);
  if (result.ok) reload();
  return result;
}

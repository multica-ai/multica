import { useMutation, useQueryClient } from "@tanstack/react-query";
import { api } from "../api";
import { larkKeys } from "./queries";

/**
 * Flips one Bot's group open-access switch.
 *
 * The installations list is the authority for what the UI renders, so the
 * cache is refetched on settle instead of being patched from the response —
 * that is also what puts the switch back where it was when the server
 * refuses the change.
 */
export function useSetLarkGroupOpenAccess(wsId: string) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: ({ installationId, enabled }: { installationId: string; enabled: boolean }) =>
      api.setLarkInstallationGroupOpenAccess(wsId, installationId, enabled),
    onSettled: () =>
      queryClient.invalidateQueries({ queryKey: larkKeys.installations(wsId) }),
  });
}

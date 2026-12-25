import { useMutation, useQueryClient } from "@tanstack/react-query";
import { api } from "@multica/core/api";
import { useAuthStore } from "@multica/core/auth";
import { paths, useHasOnboarded } from "@multica/core/paths";
import { isWorkspaceMulticaV1Enabled } from "@multica/core/navigation";
import type { Invitation } from "@multica/core/types";
import {
  workspaceKeys,
  workspaceListOptions,
} from "@multica/core/workspace/queries";
import { useNavigation } from "../navigation";

/**
 * Accept / decline for a pending invitation. The invitations page is the only
 * surface that answers invitations; the workspace switcher links to it.
 */
export function useInvitationActions() {
  const queryClient = useQueryClient();
  const { push } = useNavigation();
  const hasOnboarded = useHasOnboarded();

  const accept = useMutation({
    mutationFn: async ({ invitation, name }: { invitation: Invitation; name?: string }) => {
      // The name comes first: joining ends the invitation, and with it the one
      // screen that asks. Leaving in between brings the person back here.
      const { user, setUser, refreshMe } = useAuthStore.getState();
      if (name && name !== user?.name) setUser(await api.updateMe({ name }));
      await api.acceptInvitation(invitation.id);
      // The accept transaction already sets onboarded_at; this records that
      // the person came through the invited flow, which also settles the
      // layout tour for accounts onboarded long ago, and updates the local
      // user before guards and the tour look at it. Losing the record is
      // fine, but a new user must be onboarded locally before entering the
      // workspace or its layout bounces back to onboarding.
      try {
        setUser(
          await api.markOnboardingComplete({
            completion_path: "invite_accept",
            workspace_id: invitation.workspace_id,
          }),
        );
      } catch {
        if (!hasOnboarded) await refreshMe();
      }
      // staleTime: 0 forces a real fetch — the joined workspace has to be in
      // the list before its slug can be resolved.
      return queryClient.fetchQuery({ ...workspaceListOptions(), staleTime: 0 });
    },
    // Land inside the joined workspace; staying put and just dropping the
    // invitation reads as nothing happened (MUL-820).
    onSuccess: (workspaces, { invitation }) => {
      const joined = workspaces.find((w) => w.id === invitation.workspace_id);
      if (!joined) return;
      const target = paths.workspace(joined.slug);
      // Multica 1.0 starts from the projects (MUL-11767).
      push(isWorkspaceMulticaV1Enabled(joined) ? target.projects() : target.issues());
    },
    // On failure the invitation was usually concluded on another surface
    // while it was on screen, or the join went through and a later step
    // failed; refetch both so the page reflects what the server has.
    onSettled: () => {
      queryClient.invalidateQueries({ queryKey: workspaceKeys.myInvitations() });
      queryClient.invalidateQueries({ queryKey: workspaceKeys.list() });
    },
  });

  const decline = useMutation({
    mutationFn: (invitation: Invitation) => api.declineInvitation(invitation.id),
    onSettled: () => {
      queryClient.invalidateQueries({ queryKey: workspaceKeys.myInvitations() });
    },
  });

  return { accept, decline };
}

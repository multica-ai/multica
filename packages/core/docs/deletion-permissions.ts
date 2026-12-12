import type { Agent, DocVisibility, MemberRole } from "../types";

// Mirrors the server rule (requireDocDeletion). The server stays
// authoritative; this only decides whether delete is offered. Private docs and
// folders are deletable only by their owner; workspace docs and folders are
// deletable by owners/admins, their creator, or the creating agent's owner.
// Guests have no docs at all.
export function canDeleteDoc(
  item: {
    createdByType: "member" | "agent";
    createdById: string;
    visibility?: DocVisibility;
    ownerId?: string | null;
  },
  userId: string | null,
  role: MemberRole | null,
  agents: readonly Pick<Agent, "id" | "owner_id">[],
): boolean {
  if (!userId || !role || role === "guest") return false;
  if (item.visibility === "private") {
    return item.ownerId === userId;
  }
  if (role === "owner" || role === "admin") return true;
  if (item.createdByType === "member") return item.createdById === userId;
  return agents.some(
    (agent) => agent.id === item.createdById && agent.owner_id === userId,
  );
}

// Mirrors the server rule (canReclaimDocItem): workspace owners/admins, the
// member who created the item, or the current owner of the creating agent may
// reclaim a workspace doc/folder into their private space.
export function canReclaimDoc(
  item: {
    createdByType: "member" | "agent";
    createdById: string;
    visibility?: DocVisibility;
  },
  userId: string | null,
  role: MemberRole | null,
  agents: readonly Pick<Agent, "id" | "owner_id">[],
): boolean {
  if (!userId || !role || role === "guest") return false;
  if (item.visibility === "private") return false;
  if (role === "owner" || role === "admin") return true;
  if (item.createdByType === "member") return item.createdById === userId;
  return agents.some(
    (agent) => agent.id === item.createdById && agent.owner_id === userId,
  );
}

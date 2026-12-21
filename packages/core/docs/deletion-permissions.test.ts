// @vitest-environment node
import { describe, expect, it } from "vitest";
import { canDeleteDoc, canReclaimDoc } from "./deletion-permissions";

describe("doc deletion and reclaim permissions", () => {
  const agents = [
    { id: "agent-alice", owner_id: "alice" },
    { id: "agent-bob", owner_id: "bob" },
  ];

  it("restricts private doc deletion strictly to its owner (no admin bypass)", () => {
    const privateDoc = {
      visibility: "private" as const,
      ownerId: "alice",
      createdByType: "member" as const,
      createdById: "alice",
    };
    expect(canDeleteDoc(privateDoc, "alice", "member", agents)).toBe(true);
    expect(canDeleteDoc(privateDoc, "bob", "owner", agents)).toBe(false);
    expect(canDeleteDoc(privateDoc, "bob", "admin", agents)).toBe(false);
    expect(canDeleteDoc(privateDoc, "alice", "guest", agents)).toBe(false);
  });

  it("allows deleting agent-created private doc by its human owner", () => {
    const agentPrivateDoc = {
      visibility: "private" as const,
      ownerId: "alice",
      createdByType: "agent" as const,
      createdById: "agent-alice",
    };
    expect(canDeleteDoc(agentPrivateDoc, "alice", "member", agents)).toBe(true);
    expect(canDeleteDoc(agentPrivateDoc, "bob", "owner", agents)).toBe(false);
  });

  it("allows reclaiming workspace docs only for creator, creating agent's owner, or admin/owner", () => {
    const aliceWsDoc = {
      visibility: "workspace" as const,
      createdByType: "member" as const,
      createdById: "alice",
    };
    expect(canReclaimDoc(aliceWsDoc, "alice", "member", agents)).toBe(true);
    expect(canReclaimDoc(aliceWsDoc, "bob", "member", agents)).toBe(false);
    expect(canReclaimDoc(aliceWsDoc, "bob", "admin", agents)).toBe(true);
    expect(canReclaimDoc(aliceWsDoc, "bob", "owner", agents)).toBe(true);
    expect(canReclaimDoc(aliceWsDoc, "alice", "guest", agents)).toBe(false);

    const agentWsDoc = {
      visibility: "workspace" as const,
      createdByType: "agent" as const,
      createdById: "agent-alice",
    };
    expect(canReclaimDoc(agentWsDoc, "alice", "member", agents)).toBe(true);
    expect(canReclaimDoc(agentWsDoc, "bob", "member", agents)).toBe(false);

    expect(
      canReclaimDoc({ ...aliceWsDoc, visibility: "private" }, "alice", "owner", agents),
    ).toBe(false);
  });
});

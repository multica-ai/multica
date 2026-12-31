// @vitest-environment jsdom

import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, cleanup, renderHook, waitFor } from "@testing-library/react";
import type { ReactNode } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import {
  buildCreateAgentRequest,
  buildDuplicateDraft,
  EMPTY_AGENT_DRAFT,
  toStoredAgentDraft,
  useManualAgentDraftStore,
  type AgentDraft,
  type StoredAgentDraft,
} from "@multica/core/agents";
import { EMPTY_SKILL_SUMMARY } from "@multica/core/api/schemas";
import type { AgentDetail, SkillSummary } from "@multica/core/types";
import { workspaceKeys } from "@multica/core/workspace/queries";
import { useBuilderDraftSync } from "./use-builder-draft-sync";
import { useCreateAgentForm } from "./use-create-agent-form";
import { useManualDraftSync } from "./use-manual-draft-sync";

const api = vi.hoisted(() => ({
  listRuntimes: vi.fn(),
  listMembers: vi.fn(),
  listSkills: vi.fn(),
  saveAgentBuilderDraft: vi.fn(),
  suggestAgentAvatar: vi.fn(),
}));
const workspace = vi.hoisted(() => ({ id: "ws-1" }));

vi.mock("@multica/core/api", async (importOriginal) => ({
  ...await importOriginal<typeof import("@multica/core/api")>(),
  api,
}));
vi.mock("@multica/core/hooks", () => ({
  useWorkspaceId: () => workspace.id,
}));
vi.mock("@multica/core/auth", () => ({
  useAuthStore: Object.assign(
    (selector: (state: { user: null }) => unknown) => selector({ user: null }),
    { getState: () => ({ user: null }) },
  ),
}));

const skill = { ...EMPTY_SKILL_SUMMARY, id: "keep", workspace_id: "ws-1" };
const deletedSkill = { ...skill, id: "deleted" };
const staleDraft = (): AgentDraft => ({
  ...EMPTY_AGENT_DRAFT,
  name: "My edited agent",
  instructions: "Keep my instructions",
  runtimeId: "runtime-1",
  skillIds: new Set([skill.id, deletedSkill.id]),
});

describe("useCreateAgentForm skill reconciliation", () => {
  let qc: QueryClient;

  function Wrapper({ children }: { children: ReactNode }) {
    return <QueryClientProvider client={qc}>{children}</QueryClientProvider>;
  }

  beforeEach(() => {
    workspace.id = "ws-1";
    qc = new QueryClient({
      defaultOptions: { queries: { retry: false, staleTime: Infinity } },
    });
    vi.clearAllMocks();
    api.listRuntimes.mockResolvedValue([]);
    api.listMembers.mockResolvedValue([]);
    api.listSkills.mockResolvedValue([skill]);
    api.saveAgentBuilderDraft.mockResolvedValue(undefined);
    api.suggestAgentAvatar.mockResolvedValue(null);
  });

  afterEach(() => {
    cleanup();
    qc.clear();
    useManualAgentDraftStore.getState().clearDraft();
  });

  it("keeps the same robot behind a manual choice even if the preview arrives late", async () => {
    const url = "/api/agent-avatars/v1/25.png";
    let resolve!: (value: string) => void;
    api.suggestAgentAvatar.mockReturnValue(new Promise<string>((done) => { resolve = done; }));
    const { result } = renderHook(() => useCreateAgentForm({
      runtimeSeed: { ready: true, runtimeId: "rt" },
    }), { wrapper: Wrapper });
    const avatar = () => buildCreateAgentRequest({
      draft: result.current.draft, runtimeId: "rt",
    }).avatar_url;
    act(() => result.current.setDraft((d) => ({ ...d, avatarUrl: "emoji:🚀" })));
    await act(async () => resolve(url));
    await waitFor(() => expect(result.current.draft.defaultAvatarUrl).toBe(url));
    expect(avatar()).toBe("emoji:🚀");
    act(() => result.current.setDraft((d) => ({ ...d, avatarUrl: null, name: "Renamed" })));
    expect(avatar()).toBe(url);
    expect(api.suggestAgentAvatar).toHaveBeenCalledTimes(1);
  });

  it("drops a pending builder edit when the user restores the saved text", () => {
    const stored = toStoredAgentDraft({
      ...EMPTY_AGENT_DRAFT, runtimeId: "rt", instructions: "Approved",
    }, null);
    const { result, unmount } = renderHook(() => {
      const form = useCreateAgentForm({ runtimeSeed: { ready: true, runtimeId: "rt" } });
      useBuilderDraftSync({
        ...form, stored, storedSettled: true, runtimeId: "rt", sessionId: "session-1",
      });
      return form;
    }, { wrapper: Wrapper });
    act(() => result.current.setDraft((d) => ({ ...d, instructions: "Discarded" })));
    act(() => result.current.setDraft((d) => ({ ...d, instructions: "Approved" })));
    unmount();
    expect(api.saveAgentBuilderDraft).not.toHaveBeenCalled();
  });

  it("restores the original robot when clearing an override in a resumed AI draft", () => {
    const defaultAvatarUrl = "/api/agent-avatars/v1/31.png";
    const stored = toStoredAgentDraft({
      ...EMPTY_AGENT_DRAFT, avatarUrl: "emoji:🚀", defaultAvatarUrl,
    }, null);
    const { result } = renderHook(() => {
      const form = useCreateAgentForm({ runtimeSeed: { ready: true, runtimeId: "rt" } });
      useBuilderDraftSync({
        ...form, stored, storedSettled: true, runtimeId: "rt", sessionId: "session-1",
      });
      return form;
    }, { wrapper: Wrapper });
    expect(result.current.draft.avatarUrl).toBe("emoji:🚀");
    act(() => result.current.setDraft((d) => ({ ...d, avatarUrl: null })));
    const request = buildCreateAgentRequest({ draft: result.current.draft, runtimeId: "rt" });
    expect(request.avatar_url).toBe(defaultAvatarUrl);
    expect(api.suggestAgentAvatar).not.toHaveBeenCalled();
  });

  it("waits for a successful catalog before pruning a draft", async () => {
    let resolveSkills!: (skills: SkillSummary[]) => void;
    api.listSkills.mockReturnValue(new Promise<SkillSummary[]>((resolve) => {
      resolveSkills = resolve;
    }));
    const { result } = renderHook(() => useCreateAgentForm(), { wrapper: Wrapper });
    const draft = staleDraft();
    act(() => result.current.setDraft(draft));
    expect(result.current.draft).toBe(draft);

    await act(async () => resolveSkills([skill]));
    await waitFor(() => expect([...result.current.draft.skillIds]).toEqual([skill.id]));
    expect(result.current.draft).toEqual({ ...draft, skillIds: new Set([skill.id]) });
    expect(result.current.draft.skillIds.size).toBe(result.current.workspaceSkills.length);
    expect(buildCreateAgentRequest({
      draft: result.current.draft,
      runtimeId: draft.runtimeId,
    }).skill_ids).toEqual([skill.id]);
  });

  it("cleans a duplicate seeded after the catalog has loaded", () => {
    qc.setQueryData(workspaceKeys.skills(workspace.id), [skill]);
    const { result } = renderHook(() => useCreateAgentForm(), { wrapper: Wrapper });
    const source: AgentDetail = {
      id: "agent-1",
      workspace_id: "ws-1",
      runtime_id: "runtime-1",
      name: "Source",
      description: "",
      instructions: "",
      avatar_url: null,
      runtime_mode: "local",
      runtime_config: {},
      custom_args: [],
      visibility: "private",
      skills: [skill, deletedSkill],
      permission_mode: "private",
      invocation_targets: [],
      status: "idle",
      max_concurrent_tasks: 1,
      model: "",
      owner_id: "user-1",
      created_at: "",
      updated_at: "",
      archived_at: null,
      archived_by: null,
    };
    act(() => result.current.setDraft(buildDuplicateDraft(source, {
      runtimes: [],
      currentUserId: null,
      fallbackRuntimeId: "runtime-1",
      nameSuffix: " copy",
    })));

    expect([...result.current.draft.skillIds]).toEqual([skill.id]);
    expect(result.current.draft.name).toBe("Source copy");
  });

  it("persists the cleaned local draft and restores it on reopening", async () => {
    qc.setQueryData(workspaceKeys.skills(workspace.id), [skill]);
    useManualAgentDraftStore.getState().setDraft({
      byOwner: { blank: { runtimeId: "runtime-1", draft: toStoredAgentDraft(staleDraft(), null) } },
    });
    const mount = () => renderHook(() => {
      const form = useCreateAgentForm();
      useManualDraftSync({ duplicateId: null, ...form, ready: true });
      return form;
    }, { wrapper: Wrapper });
    const first = mount();
    await act(async () => {});

    expect([...first.result.current.draft.skillIds]).toEqual([skill.id]);
    expect(useManualAgentDraftStore.getState().draft.byOwner.blank?.draft.skill_ids).toEqual([skill.id]);
    first.unmount();
    const second = mount();
    await act(async () => {});
    expect(second.result.current.draft).toEqual({ ...staleDraft(), skillIds: new Set([skill.id]) });
  });

  it("cleans and saves a builder draft that arrives after the catalog", () => {
    qc.setQueryData(workspaceKeys.skills(workspace.id), [skill]);
    const initialProps: {
      stored: StoredAgentDraft | null;
      storedSettled: boolean;
    } = { stored: null, storedSettled: false };
    const { result, rerender, unmount } = renderHook((props: typeof initialProps) => {
      const form = useCreateAgentForm();
      useBuilderDraftSync({
        ...form,
        ...props,
        sessionId: "session-1",
        runtimeId: "runtime-1",
      });
      return form;
    }, { initialProps, wrapper: Wrapper });
    rerender({ stored: toStoredAgentDraft(staleDraft(), "message-1"), storedSettled: true });

    expect([...result.current.draft.skillIds]).toEqual([skill.id]);
    unmount();
    expect(api.saveAgentBuilderDraft).toHaveBeenCalledWith("session-1", expect.objectContaining({
      name: staleDraft().name,
      skill_ids: [skill.id],
      applied_message_id: "message-1",
    }));
  });

  it("follows catalog deletions while preserving edits and valid selections", async () => {
    qc.setQueryData(workspaceKeys.skills(workspace.id), [skill, deletedSkill]);
    const { result } = renderHook(() => useCreateAgentForm(), { wrapper: Wrapper });
    const draft = staleDraft();
    act(() => result.current.setDraft(draft));
    expect(result.current.draft).toBe(draft);

    act(() => qc.setQueryData(workspaceKeys.skills(workspace.id), [skill]));

    await waitFor(() => expect(result.current.draft).toEqual({ ...draft, skillIds: new Set([skill.id]) }));
  });

  it("clears all selections for a successfully loaded empty catalog", () => {
    qc.setQueryData(workspaceKeys.skills(workspace.id), []);
    const { result } = renderHook(() => useCreateAgentForm(), { wrapper: Wrapper });
    act(() => result.current.setDraft(staleDraft()));

    expect(result.current.draft.skillIds.size).toBe(0);
  });

  it("preserves selections on request failure and cleans them after recovery", async () => {
    api.listSkills.mockRejectedValue(new Error("Offline"));
    const { result } = renderHook(() => useCreateAgentForm(), { wrapper: Wrapper });
    const draft = staleDraft();
    act(() => result.current.setDraft(draft));
    await waitFor(() => expect(qc.getQueryState(workspaceKeys.skills(workspace.id))?.status).toBe("error"));
    expect(result.current.draft).toBe(draft);

    api.listSkills.mockResolvedValue([skill]);
    await act(async () => { await qc.refetchQueries({ queryKey: workspaceKeys.skills(workspace.id) }); });
    await waitFor(() => expect([...result.current.draft.skillIds]).toEqual([skill.id]));
  });

  it("does not prune a late draft against cached data after a failed refresh", async () => {
    qc.setQueryData(workspaceKeys.skills(workspace.id), [skill]);
    const { result } = renderHook(() => useCreateAgentForm(), { wrapper: Wrapper });
    api.listSkills.mockRejectedValue(new Error("Offline"));
    await act(async () => { await qc.refetchQueries({ queryKey: workspaceKeys.skills(workspace.id) }); });
    await waitFor(() => expect(qc.getQueryState(workspaceKeys.skills(workspace.id))?.status).toBe("error"));

    const draft = staleDraft();
    act(() => result.current.setDraft(draft));

    expect(result.current.draft).toBe(draft);
  });

  it.each(["success", "failure", "unchanged"] as const)(
    "keeps restored selections until a stale catalog refresh settles (%s)",
    async (outcome) => {
      const addedSkill = { ...skill, id: "valid-new-skill" };
      const key = workspaceKeys.skills(workspace.id);
      qc.setQueryData(key, [skill]);
      const cachedSkills = qc.getQueryData(key);
      await qc.invalidateQueries({ queryKey: key });

      let resolveSkills!: (skills: SkillSummary[]) => void;
      let rejectSkills!: (error: Error) => void;
      api.listSkills.mockReturnValue(new Promise<SkillSummary[]>((resolve, reject) => {
        resolveSkills = resolve;
        rejectSkills = reject;
      }));
      const restoredDraft = {
        ...staleDraft(),
        skillIds: new Set([skill.id, addedSkill.id]),
      };
      useManualAgentDraftStore.getState().setDraft({
        byOwner: {
          blank: {
            runtimeId: restoredDraft.runtimeId,
            draft: toStoredAgentDraft(restoredDraft, null),
          },
        },
      });
      const { result } = renderHook(() => {
        const form = useCreateAgentForm();
        useManualDraftSync({ duplicateId: null, ...form, ready: true });
        return form;
      }, { wrapper: Wrapper });

      await act(async () => {});
      expect(qc.getQueryState(key)?.status).toBe("success");
      expect(qc.getQueryState(key)?.fetchStatus).toBe("fetching");
      expect.soft([...result.current.draft.skillIds]).toEqual([skill.id, addedSkill.id]);
      expect.soft(useManualAgentDraftStore.getState().draft.byOwner.blank?.draft.skill_ids)
        .toEqual([skill.id, addedSkill.id]);

      await act(async () => {
        if (outcome === "failure") rejectSkills(new Error("Offline"));
        else resolveSkills(outcome === "unchanged" ? [skill] : [skill, addedSkill]);
      });
      await waitFor(() => expect(qc.getQueryState(key)?.fetchStatus).toBe("idle"));
      const expectedIds = outcome === "unchanged" ? [skill.id] : [skill.id, addedSkill.id];
      await waitFor(() => expect([...result.current.draft.skillIds]).toEqual(expectedIds));
      expect(useManualAgentDraftStore.getState().draft.byOwner.blank?.draft.skill_ids)
        .toEqual(expectedIds);
      expect(result.current.draft.name).toBe(restoredDraft.name);

      // Structural sharing keeps data unchanged; fetch status must trigger reconciliation.
      if (outcome === "unchanged") expect(qc.getQueryData(key)).toBe(cachedSkills);
    },
  );

  it("waits for the current workspace catalog after switching workspaces", async () => {
    qc.setQueryData(workspaceKeys.skills("ws-1"), []);
    let resolveSkills!: (skills: SkillSummary[]) => void;
    api.listSkills.mockReturnValue(new Promise<SkillSummary[]>((resolve) => { resolveSkills = resolve; }));
    const { result, rerender } = renderHook(() => useCreateAgentForm(), { wrapper: Wrapper });
    workspace.id = "ws-2";
    rerender();
    const draft = staleDraft();
    act(() => result.current.setDraft(draft));
    expect(result.current.draft).toBe(draft);

    await act(async () => resolveSkills([{ ...skill, workspace_id: "ws-2" }]));
    await waitFor(() => expect([...result.current.draft.skillIds]).toEqual([skill.id]));
  });
});

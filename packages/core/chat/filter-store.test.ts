/** @vitest-environment jsdom */
import { beforeEach, describe, expect, it } from "vitest";
import { EMPTY_CHAT_FILTERS } from "./filters";
import { useChatFilterStore } from "./filter-store";

describe("useChatFilterStore", () => {
  beforeEach(() => {
    localStorage.clear();
    useChatFilterStore.setState({ filtersByWorkspace: {} });
  });

  it("isolates persisted filter state per workspace", () => {
    const store = useChatFilterStore.getState();
    store.setUnreadOnly("ws-1", true);
    store.toggleAgent("ws-1", "a1");
    store.setNegated("ws-1", "agent", true);
    store.setActivity("ws-2", "last_7_days");

    const ws1 = useChatFilterStore.getState().filtersByWorkspace["ws-1"];
    const ws2 = useChatFilterStore.getState().filtersByWorkspace["ws-2"];
    expect(ws1).toMatchObject({ unreadOnly: true, agentIds: ["a1"], negated: ["agent"] });
    expect(ws2).toMatchObject({ unreadOnly: false, activity: "last_7_days" });
  });

  it("clears shared dimensions on archived tab while keeping chats-tab-only criteria intact", () => {
    const store = useChatFilterStore.getState();
    store.setUnreadOnly("ws-1", true);
    store.toggleProject("ws-1", "p1");
    store.setAgentState("ws-1", "running");
    store.setWaitingOnly("ws-1", true);

    useChatFilterStore.getState().clearTabFilters("ws-1", "archived");
    const afterArchivedClear = useChatFilterStore.getState().filtersByWorkspace["ws-1"];
    expect(afterArchivedClear).toEqual({
      ...EMPTY_CHAT_FILTERS,
      agentState: "running",
      waitingOnly: true,
    });

    useChatFilterStore.getState().clearTabFilters("ws-1", "chats");
    expect(useChatFilterStore.getState().filtersByWorkspace["ws-1"]).toBeUndefined();
  });

  it("removes empty workspace entries after toggling filters back off", () => {
    const store = useChatFilterStore.getState();
    store.toggleAgent("ws-1", "a1");
    expect(useChatFilterStore.getState().filtersByWorkspace["ws-1"]).toBeDefined();

    useChatFilterStore.getState().toggleAgent("ws-1", "a1");
    expect(useChatFilterStore.getState().filtersByWorkspace["ws-1"]).toBeUndefined();
  });

  it("persists to localStorage and rehydrates sanitizing unknown values", async () => {
    localStorage.setItem(
      "multica_chat_filters_v1",
      JSON.stringify({
        state: {
          filtersByWorkspace: {
            "ws-1": {
              unreadOnly: true,
              agentIds: ["a1"],
              projectIds: [],
              activity: "invalid-preset",
              agentState: "idle",
              waitingOnly: true,
              negated: ["agent", "invalid"],
            },
            "ws-empty": {
              unreadOnly: false,
            },
          },
        },
        version: 0,
      }),
    );

    await useChatFilterStore.persist.rehydrate();
    const state = useChatFilterStore.getState().filtersByWorkspace;
    expect(state["ws-empty"]).toBeUndefined();
    expect(state["ws-1"]).toEqual({
      unreadOnly: true,
      agentIds: ["a1"],
      projectIds: [],
      activity: null,
      agentState: "idle",
      waitingOnly: true,
      negated: ["agent"],
    });
  });
});

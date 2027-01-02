// @vitest-environment jsdom
import { act, cleanup, renderHook } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { createAuthStore, registerAuthStore, useAuthStore } from "../auth";
import type { ApiClient } from "../api/client";
import { MULTICA_V1_FLAG, NEW_PROJECT_FLAG } from "../feature-flags";
import {
  V1_LAYOUT_OVERRIDE_STORAGE_KEY,
  useV1LayoutOverride,
  useV1LayoutOverrideStore,
} from "./v1-layout-override";

const V1_WORKSPACE: { feature_flags: Record<string, boolean> } = { feature_flags: { [MULTICA_V1_FLAG]: true } };
const CLASSIC_WORKSPACE = { feature_flags: { [MULTICA_V1_FLAG]: false } };
const NEW_PROJECT_ONLY_WORKSPACE = {
  feature_flags: { [NEW_PROJECT_FLAG]: true, [MULTICA_V1_FLAG]: false },
};
const BOTH_FLAGS_WORKSPACE = {
  feature_flags: { [NEW_PROJECT_FLAG]: true, [MULTICA_V1_FLAG]: true },
};

function createMemoryStorage(): Storage {
  const store = new Map<string, string>();
  return {
    get length() {
      return store.size;
    },
    clear() {
      store.clear();
    },
    getItem(key: string) {
      return store.has(key) ? store.get(key)! : null;
    },
    key(index: number) {
      return Array.from(store.keys())[index] ?? null;
    },
    removeItem(key: string) {
      store.delete(key);
    },
    setItem(key: string, value: string) {
      store.set(key, String(value));
    },
  };
}

function setSignedInUser(id: string | null) {
  useAuthStore.setState({
    user: id
      ? ({
          id,
          name: `User ${id}`,
          email: `${id}@example.com`,
          avatar_url: null,
          created_at: "",
          updated_at: "",
        } as ReturnType<typeof useAuthStore.getState>["user"])
      : null,
  });
}

describe("v1-layout-override", () => {
  beforeEach(() => {
    const storage = createMemoryStorage();
    vi.stubGlobal("localStorage", storage);
    registerAuthStore(
      createAuthStore({
        api: {} as ApiClient,
        storage,
      }),
    );
    useV1LayoutOverrideStore.setState({ classicByUserId: {} });
    setSignedInUser("user-1");
  });

  afterEach(() => {
    cleanup();
    useV1LayoutOverrideStore.setState({ classicByUserId: {} });
    setSignedInUser(null);
    vi.unstubAllGlobals();
  });

  it("hides the toggle and keeps v1 disabled when workspace does not enable multica_v1", () => {
    const { result } = renderHook(() => useV1LayoutOverride(CLASSIC_WORKSPACE));

    expect(result.current.workspaceV1).toBe(false);
    expect(result.current.v1LayoutEnabled).toBe(false);
    expect(result.current.canToggleLayout).toBe(false);
  });

  it("keeps classic layout and hides layout toggle for the new Projects without multica_v1", () => {
    const { result } = renderHook(() => useV1LayoutOverride(NEW_PROJECT_ONLY_WORKSPACE));

    expect(result.current.workspaceV1).toBe(false);
    expect(result.current.v1LayoutEnabled).toBe(false);
    expect(result.current.canToggleLayout).toBe(false);
  });

  it("matches full v1 layout behavior when multica_v1 is enabled", () => {
    const { result } = renderHook(() => useV1LayoutOverride(BOTH_FLAGS_WORKSPACE));

    expect(result.current.workspaceV1).toBe(true);
    expect(result.current.v1LayoutEnabled).toBe(true);
    expect(result.current.canToggleLayout).toBe(true);
  });

  it("enables v1 layout by default in a multica_v1 workspace and toggles bidirectionally", () => {
    const { result } = renderHook(() => useV1LayoutOverride(V1_WORKSPACE));

    expect(result.current.workspaceV1).toBe(true);
    expect(result.current.preferClassic).toBe(false);
    expect(result.current.v1LayoutEnabled).toBe(true);
    expect(result.current.canToggleLayout).toBe(true);

    act(() => {
      result.current.toggleLayout();
    });

    expect(result.current.preferClassic).toBe(true);
    expect(result.current.v1LayoutEnabled).toBe(false);
    expect(result.current.canToggleLayout).toBe(true);

    // Persisted in localStorage under the current user ID.
    const raw = localStorage.getItem(V1_LAYOUT_OVERRIDE_STORAGE_KEY);
    expect(raw).not.toBeNull();
    expect(JSON.parse(raw!).state.classicByUserId).toEqual({ "user-1": true });

    act(() => {
      result.current.toggleLayout();
    });

    expect(result.current.preferClassic).toBe(false);
    expect(result.current.v1LayoutEnabled).toBe(true);
    expect(
      JSON.parse(localStorage.getItem(V1_LAYOUT_OVERRIDE_STORAGE_KEY)!).state
        .classicByUserId,
    ).toEqual({});
  });

  it.each([
    [{}, false, false, false],
    [{ new_layout: true }, true, false, false],
    [{ new_inbox: true }, false, true, false],
    [{ new_layout: true, new_inbox: true }, true, true, false],
    [{ multica_v1: true, new_layout: false }, false, true, true],
    [{ multica_v1: true, new_inbox: false }, true, false, true],
  ] as const)("resolves independent workspace choices %j", (flags, layout, inbox, automation) => {
    const { result } = renderHook(() => useV1LayoutOverride({ feature_flags: flags }));
    expect(result.current).toMatchObject({
      canToggleLayout: layout, v1LayoutEnabled: layout, v1InboxEnabled: inbox, v1AutomationEnabled: automation,
    });
  });

  it("keeps the classic choice across workspaces and rehydration without overriding an explicit Inbox", async () => {
    const { result, rerender } = renderHook(
      (workspace: { feature_flags: Record<string, boolean> }) => useV1LayoutOverride(workspace),
      { initialProps: V1_WORKSPACE },
    );
    act(() => result.current.toggleLayout());
    expect(result.current).toMatchObject({ v1LayoutEnabled: false, v1InboxEnabled: false, v1AutomationEnabled: false });
    rerender({ feature_flags: { new_layout: false, new_inbox: true } });
    expect(result.current).toMatchObject({ canToggleLayout: false, v1InboxEnabled: true });
    await act(() => useV1LayoutOverrideStore.persist.rehydrate());
    rerender({ feature_flags: { new_layout: true, new_inbox: true } });
    expect(result.current).toMatchObject({ canToggleLayout: true, v1LayoutEnabled: false, v1InboxEnabled: true });
    rerender(V1_WORKSPACE);
    expect(result.current).toMatchObject({ preferClassic: true, v1InboxEnabled: false });
  });

  it("isolates preferences per signed-in user on the same browser", () => {
    const { result } = renderHook(() => useV1LayoutOverride(V1_WORKSPACE));

    act(() => {
      result.current.setPreferClassic(true);
    });
    expect(result.current.v1LayoutEnabled).toBe(false);

    // Switching to another account leaves user-2 on the default v1 layout.
    act(() => {
      setSignedInUser("user-2");
    });
    expect(result.current.preferClassic).toBe(false);
    expect(result.current.v1LayoutEnabled).toBe(true);

    // Switching back to user-1 restores user-1's classic preference.
    act(() => {
      setSignedInUser("user-1");
    });
    expect(result.current.preferClassic).toBe(true);
    expect(result.current.v1LayoutEnabled).toBe(false);
  });

  it("syncs across browser tabs via storage events", () => {
    const { result } = renderHook(() => useV1LayoutOverride(V1_WORKSPACE));
    expect(result.current.v1LayoutEnabled).toBe(true);

    const payload = JSON.stringify({
      state: { classicByUserId: { "user-1": true } },
      version: 0,
    });
    localStorage.setItem(V1_LAYOUT_OVERRIDE_STORAGE_KEY, payload);

    act(() => {
      window.dispatchEvent(
        new StorageEvent("storage", {
          key: V1_LAYOUT_OVERRIDE_STORAGE_KEY,
          newValue: payload,
        }),
      );
    });

    expect(result.current.preferClassic).toBe(true);
    expect(result.current.v1LayoutEnabled).toBe(false);

    // Clearing the key in another tab resets the override back to v1.
    localStorage.removeItem(V1_LAYOUT_OVERRIDE_STORAGE_KEY);
    act(() => {
      window.dispatchEvent(
        new StorageEvent("storage", {
          key: V1_LAYOUT_OVERRIDE_STORAGE_KEY,
          newValue: null,
        }),
      );
    });

    expect(result.current.preferClassic).toBe(false);
    expect(result.current.v1LayoutEnabled).toBe(true);
  });

  it("ignores malformed persisted entries on rehydrate", async () => {
    localStorage.setItem(
      V1_LAYOUT_OVERRIDE_STORAGE_KEY,
      JSON.stringify({
        state: {
          classicByUserId: {
            "user-1": true,
            "bad-false": false,
            "bad-str": "yes",
            "": true,
          },
        },
        version: 0,
      }),
    );

    await act(async () => {
      await useV1LayoutOverrideStore.persist.rehydrate();
    });

    expect(useV1LayoutOverrideStore.getState().classicByUserId).toEqual({
      "user-1": true,
    });
  });
});

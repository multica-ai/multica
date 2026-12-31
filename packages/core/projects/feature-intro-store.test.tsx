// @vitest-environment jsdom
import { act, renderHook } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it } from "vitest";
import { createAuthStore, registerAuthStore, useAuthStore } from "../auth";
import type { ApiClient } from "../api/client";
import { MULTICA_V1_FLAG, NEW_PROJECT_FLAG } from "../feature-flags";
import { defaultStorage } from "../platform/storage";
import {
  PROJECTS_FEATURE_INTRO_STORAGE_KEY,
  isProjectsFeatureIntroWorkspace,
  useProjectsFeatureIntroSeen,
  useProjectsFeatureIntroStore,
} from "./feature-intro-store";

describe("isProjectsFeatureIntroWorkspace", () => {
  it("is true only when the server supports the new Projects and multica_v1 is off or absent", () => {
    expect(isProjectsFeatureIntroWorkspace(null)).toBe(false);
    expect(isProjectsFeatureIntroWorkspace({})).toBe(false);
    expect(
      isProjectsFeatureIntroWorkspace({
        feature_flags: { [NEW_PROJECT_FLAG]: false, [MULTICA_V1_FLAG]: false },
      }),
    ).toBe(false);
    expect(
      isProjectsFeatureIntroWorkspace({
        feature_flags: { [NEW_PROJECT_FLAG]: true, [MULTICA_V1_FLAG]: false },
      }),
    ).toBe(true);
    expect(
      isProjectsFeatureIntroWorkspace({
        feature_flags: { [NEW_PROJECT_FLAG]: true },
      }),
    ).toBe(true);
    expect(
      isProjectsFeatureIntroWorkspace({
        feature_flags: { [NEW_PROJECT_FLAG]: false, [MULTICA_V1_FLAG]: true },
      }),
    ).toBe(false);
    expect(
      isProjectsFeatureIntroWorkspace({
        feature_flags: { [NEW_PROJECT_FLAG]: true, [MULTICA_V1_FLAG]: true },
      }),
    ).toBe(false);
  });
});

describe("useProjectsFeatureIntroSeen", () => {
  beforeEach(() => {
    window.localStorage.clear();
    useProjectsFeatureIntroStore.setState({ seenByUserId: {} });
    registerAuthStore(
      createAuthStore({ api: {} as ApiClient, storage: defaultStorage }),
    );
    useAuthStore.setState({
      user: {
        id: "user-a",
        name: "Alice",
        email: "alice@example.com",
      } as never,
      isLoading: false,
    });
  });

  afterEach(() => {
    window.localStorage.clear();
  });

  it("isolates seen state per user and persists across reloads", () => {
    const { result, rerender } = renderHook(() => useProjectsFeatureIntroSeen());
    expect(result.current.userId).toBe("user-a");
    expect(result.current.seen).toBe(false);

    act(() => {
      result.current.markSeen();
    });
    expect(result.current.seen).toBe(true);
    expect(window.localStorage.getItem(PROJECTS_FEATURE_INTRO_STORAGE_KEY)).toContain(
      '"user-a":true',
    );

    // Switching to another account on the same device does not suppress it.
    act(() => {
      useAuthStore.setState({
        user: {
          id: "user-b",
          name: "Bob",
          email: "bob@example.com",
        } as never,
      });
    });
    rerender();
    expect(result.current.userId).toBe("user-b");
    expect(result.current.seen).toBe(false);

    // Returning to user-a retains the seen marker.
    act(() => {
      useAuthStore.setState({
        user: {
          id: "user-a",
          name: "Alice",
          email: "alice@example.com",
        } as never,
      });
    });
    rerender();
    expect(result.current.seen).toBe(true);
  });

  it("syncs dismissals from another tab via storage events", () => {
    const { result } = renderHook(() => useProjectsFeatureIntroSeen());
    expect(result.current.seen).toBe(false);

    const serialized = JSON.stringify({
      state: { seenByUserId: { "user-a": true } },
      version: 0,
    });
    window.localStorage.setItem(PROJECTS_FEATURE_INTRO_STORAGE_KEY, serialized);
    act(() => {
      window.dispatchEvent(
        new StorageEvent("storage", {
          key: PROJECTS_FEATURE_INTRO_STORAGE_KEY,
          newValue: serialized,
        }),
      );
    });
    expect(result.current.seen).toBe(true);
  });

  it("sanitizes malformed persisted values on rehydrate", () => {
    const malformed = JSON.stringify({
      state: { seenByUserId: { "": true, "user-a": "nope", "user-b": true } },
      version: 0,
    });
    window.localStorage.setItem(PROJECTS_FEATURE_INTRO_STORAGE_KEY, malformed);
    act(() => {
      void useProjectsFeatureIntroStore.persist.rehydrate();
    });
    expect(useProjectsFeatureIntroStore.getState().seenByUserId).toEqual({
      "user-b": true,
    });
  });
});

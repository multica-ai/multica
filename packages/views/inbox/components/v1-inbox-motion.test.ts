// @vitest-environment node
import { describe, expect, it } from "vitest";
import {
  V1_INBOX_MOTION_BURST_LIMIT,
  computeV1InboxMotion,
  type V1InboxMotionSnapshot,
} from "./v1-inbox-motion";

describe("computeV1InboxMotion", () => {
  it("establishes a silent baseline on initial mount", () => {
    const res = computeV1InboxMotion(null, {
      scopeKey: "ws-1:all",
      needsMeKeys: ["iss-1", "iss-2"],
      workingKeys: ["iss-3"],
      workingOpen: true,
      reducedMotion: false,
      now: 1000,
    });

    expect(res.state.allowExit).toBe(false);
    expect(res.state.enterNeedsMeKeys.size).toBe(0);
    expect(res.state.enterWorkingKeys.size).toBe(0);
    expect(res.state.workingArrivals.size).toBe(0);
    expect(res.state.workingShelfEntering).toBe(false);
    expect(res.state.collapsedPulseToken).toBe(0);
  });

  it("stays silent while initial working data hydrates and only animates subsequent live changes", () => {
    // Notifications arrive first while working snapshot is still loading.
    const hydrating = computeV1InboxMotion(null, {
      scopeKey: "ws-1:all",
      isHydrating: true,
      needsMeKeys: ["iss-1", "iss-2"],
      workingKeys: [],
      workingOpen: true,
      reducedMotion: false,
      now: 1000,
    });
    expect(hydrating.state.allowExit).toBe(false);
    expect(hydrating.state.workingShelfEntering).toBe(false);

    // Initial working snapshot lands: must settle silently with zero shelf/row animation.
    const settled = computeV1InboxMotion(hydrating.nextSnapshot, {
      scopeKey: "ws-1:all",
      isHydrating: false,
      needsMeKeys: ["iss-2"],
      workingKeys: ["iss-1", "iss-3"],
      workingOpen: true,
      reducedMotion: false,
      now: 1080,
    });
    expect(settled.state.allowExit).toBe(false);
    expect(settled.state.workingShelfEntering).toBe(false);
    expect(settled.state.enterWorkingKeys.size).toBe(0);
    expect(settled.state.workingArrivals.size).toBe(0);
    expect(settled.state.collapsedPulseToken).toBe(0);

    // Subsequent live change after hydration animates normally.
    const liveMove = computeV1InboxMotion(settled.nextSnapshot, {
      scopeKey: "ws-1:all",
      isHydrating: false,
      needsMeKeys: [],
      workingKeys: ["iss-2", "iss-1", "iss-3"],
      workingOpen: true,
      reducedMotion: false,
      now: 1400,
    });
    expect(liveMove.state.allowExit).toBe(true);
    expect(liveMove.state.enterWorkingKeys.has("iss-2")).toBe(true);
    expect(liveMove.state.workingArrivals.has("iss-2")).toBe(true);
  });

  it("animates a live Needs me -> Working transfer with arrival highlight", () => {
    const base = computeV1InboxMotion(null, {
      scopeKey: "ws-1:all",
      needsMeKeys: ["iss-1", "iss-2"],
      workingKeys: ["iss-3"],
      workingOpen: true,
      reducedMotion: false,
      now: 1000,
    }).nextSnapshot;

    const moved = computeV1InboxMotion(base, {
      scopeKey: "ws-1:all",
      needsMeKeys: ["iss-2"],
      workingKeys: ["iss-1", "iss-3"],
      workingOpen: true,
      reducedMotion: false,
      now: 1200,
    });

    expect(moved.state.allowExit).toBe(true);
    expect(moved.state.enterWorkingKeys.has("iss-1")).toBe(true);
    expect(moved.state.workingArrivals.has("iss-1")).toBe(true);
    expect(moved.state.workingShelfEntering).toBe(false);
  });

  it("animates split-event Needs me -> Working transfers under auto-archive across separate snapshots", () => {
    let snap: V1InboxMotionSnapshot = computeV1InboxMotion(null, {
      scopeKey: "ws-1:all",
      needsMeKeys: ["iss-1", "iss-2"],
      workingKeys: ["iss-3"],
      workingOpen: true,
      reducedMotion: false,
      now: 1000,
    }).nextSnapshot;

    // Tick 1: auto-archive removes iss-1 from Needs me before task snapshot arrives.
    const tick1 = computeV1InboxMotion(snap, {
      scopeKey: "ws-1:all",
      needsMeKeys: ["iss-2"],
      workingKeys: ["iss-3"],
      workingOpen: true,
      reducedMotion: false,
      now: 1100,
    });
    expect(tick1.state.allowExit).toBe(true);
    snap = tick1.nextSnapshot;

    // Tick 2: agent task starts and iss-1 enters Working.
    const tick2 = computeV1InboxMotion(snap, {
      scopeKey: "ws-1:all",
      needsMeKeys: ["iss-2"],
      workingKeys: ["iss-1", "iss-3"],
      workingOpen: true,
      reducedMotion: false,
      now: 1300,
    });
    expect(tick2.state.enterWorkingKeys.has("iss-1")).toBe(true);
    expect(tick2.state.workingArrivals.has("iss-1")).toBe(true);
  });

  it("animates symmetric Working -> Needs me returns with arrival highlight", () => {
    const base = computeV1InboxMotion(null, {
      scopeKey: "ws-1:all",
      needsMeKeys: ["iss-2"],
      workingKeys: ["iss-1"],
      workingOpen: true,
      reducedMotion: false,
      now: 1000,
    }).nextSnapshot;

    const returned = computeV1InboxMotion(base, {
      scopeKey: "ws-1:all",
      needsMeKeys: ["iss-1", "iss-2"],
      workingKeys: [],
      workingOpen: true,
      reducedMotion: false,
      now: 1250,
    });

    expect(returned.state.enterNeedsMeKeys.has("iss-1")).toBe(true);
    expect(returned.state.needsMeArrivals.has("iss-1")).toBe(true);
  });

  it("suppresses per-row height animation on 0 -> 1 Working shelf appear while keeping arrival wash", () => {
    const base = computeV1InboxMotion(null, {
      scopeKey: "ws-1:all",
      needsMeKeys: ["iss-1", "iss-2"],
      workingKeys: [],
      workingOpen: true,
      reducedMotion: false,
      now: 1000,
    }).nextSnapshot;

    const appeared = computeV1InboxMotion(base, {
      scopeKey: "ws-1:all",
      needsMeKeys: ["iss-2"],
      workingKeys: ["iss-1"],
      workingOpen: true,
      reducedMotion: false,
      now: 1200,
    });

    expect(appeared.state.workingShelfEntering).toBe(true);
    expect(appeared.state.enterWorkingKeys.size).toBe(0);
    expect(appeared.state.workingArrivals.has("iss-1")).toBe(true);
  });

  it("pulses the collapsed Working header instead of animating hidden rows when shelf is collapsed", () => {
    const base = computeV1InboxMotion(null, {
      scopeKey: "ws-1:all",
      needsMeKeys: ["iss-1"],
      workingKeys: ["iss-2"],
      workingOpen: false,
      reducedMotion: false,
      now: 1000,
    }).nextSnapshot;

    const moved = computeV1InboxMotion(base, {
      scopeKey: "ws-1:all",
      needsMeKeys: [],
      workingKeys: ["iss-1", "iss-2"],
      workingOpen: false,
      reducedMotion: false,
      now: 1150,
    });

    expect(moved.state.collapsedPulseToken).toBe(1);
    expect(moved.state.enterWorkingKeys.size).toBe(0);
    expect(moved.state.workingArrivals.size).toBe(0);
  });

  it("does not animate existing Working rows when manually expanding the shelf", () => {
    const base = computeV1InboxMotion(null, {
      scopeKey: "ws-1:all",
      needsMeKeys: ["iss-1"],
      workingKeys: ["iss-2", "iss-3"],
      workingOpen: false,
      reducedMotion: false,
      now: 1000,
    }).nextSnapshot;

    const expanded = computeV1InboxMotion(base, {
      scopeKey: "ws-1:all",
      needsMeKeys: ["iss-1"],
      workingKeys: ["iss-2", "iss-3"],
      workingOpen: true,
      reducedMotion: false,
      now: 1200,
    });

    expect(expanded.state.enterWorkingKeys.size).toBe(0);
    expect(expanded.state.workingArrivals.size).toBe(0);
    expect(expanded.state.collapsedPulseToken).toBe(0);
  });

  it("suppresses motion on scope/filter reset, bulk bursts, and reduced motion", () => {
    const base = computeV1InboxMotion(null, {
      scopeKey: "ws-1:all",
      needsMeKeys: ["a", "b"],
      workingKeys: ["c"],
      workingOpen: true,
      reducedMotion: false,
      now: 1000,
    }).nextSnapshot;

    const filterChanged = computeV1InboxMotion(base, {
      scopeKey: "ws-1:unread",
      needsMeKeys: ["a"],
      workingKeys: ["b", "c"],
      workingOpen: true,
      reducedMotion: false,
      now: 1100,
    });
    expect(filterChanged.state.allowExit).toBe(false);
    expect(filterChanged.state.enterWorkingKeys.size).toBe(0);

    const burstKeys = Array.from(
      { length: V1_INBOX_MOTION_BURST_LIMIT + 2 },
      (_, i) => `burst-${i}`,
    );
    const burst = computeV1InboxMotion(base, {
      scopeKey: "ws-1:all",
      needsMeKeys: burstKeys,
      workingKeys: ["c"],
      workingOpen: true,
      reducedMotion: false,
      now: 1100,
    });
    expect(burst.state.allowExit).toBe(false);
    expect(burst.state.enterNeedsMeKeys.size).toBe(0);

    const reduced = computeV1InboxMotion(base, {
      scopeKey: "ws-1:all",
      needsMeKeys: ["b"],
      workingKeys: ["a", "c"],
      workingOpen: true,
      reducedMotion: true,
      now: 1100,
    });
    expect(reduced.state.allowExit).toBe(false);
    expect(reduced.state.enterWorkingKeys.size).toBe(0);
    expect(reduced.state.workingArrivals.size).toBe(0);
  });
});

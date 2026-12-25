// @vitest-environment node
import { setFlagsFromString } from "node:v8";
import { runInNewContext } from "node:vm";
import { describe, expect, it } from "vitest";
import {
  NotificationGate,
  parseNativeNotificationPayload,
  ShownNotifications,
} from "./notification-gate";

describe("NotificationGate", () => {
  it("suppresses native notifications while any app window is focused", () => {
    const gate = new NotificationGate();
    expect(gate.shouldShow("item-1", true)).toBe(false);
  });

  it("shows only the first renderer event for an inbox item", () => {
    const gate = new NotificationGate();
    expect(gate.shouldShow("item-1", false)).toBe(true);
    expect(gate.shouldShow("item-1", false)).toBe(false);
  });

  it("still deduplicates an item when focus suppresses it", () => {
    const gate = new NotificationGate();
    expect(gate.shouldShow("item-1", true)).toBe(false);
    expect(gate.shouldShow("item-1", false)).toBe(false);
  });

  it("bounds remembered ids without blocking newer items", () => {
    const gate = new NotificationGate(2);
    expect(gate.shouldShow("item-1", false)).toBe(true);
    expect(gate.shouldShow("item-2", false)).toBe(true);
    expect(gate.shouldShow("item-3", false)).toBe(true);
    expect(gate.shouldShow("item-1", false)).toBe(true);
  });
});

describe("ShownNotifications", () => {
  // Collection is observed directly: a held object must survive a forced GC,
  // and one nobody holds must not, or the check would prove nothing.
  setFlagsFromString("--expose-gc");
  const collectGarbage = runInNewContext("gc") as () => void;
  const showWith = (shown: ShownNotifications<object>) => {
    const notification = {};
    shown.hold(notification);
    return new WeakRef(notification);
  };
  const settle = async () => {
    await new Promise((resolve) => setImmediate(resolve));
    collectGarbage();
  };

  it("keeps a shown notification alive until it is released", async () => {
    const shown = new ShownNotifications<object>();
    const ref = showWith(shown);
    await settle();
    expect(ref.deref()).toBeDefined();

    shown.release(ref.deref()!);
    await settle();
    expect(ref.deref()).toBeUndefined();
  });

  it("drops the oldest notification past the limit", async () => {
    const shown = new ShownNotifications<object>(2);
    const refs = [showWith(shown), showWith(shown), showWith(shown)];
    await settle();
    expect(refs.map((ref) => ref.deref() !== undefined)).toEqual([false, true, true]);
  });
});

describe("parseNativeNotificationPayload", () => {
  it("only accepts a project with an explicit session", () => {
    const target = { slug: "acme", itemId: "project:m", projectId: "p", chatSessionId: "s", title: "Project · New reply", body: "" };
    expect(parseNativeNotificationPayload(target)).toEqual(target);
    expect(parseNativeNotificationPayload({ ...target, projectId: "" })).toBeNull();
    expect(parseNativeNotificationPayload({ ...target, chatSessionId: undefined, issueKey: "issue" })).toBeNull();
  });

  it("accepts a direct Chat target without an inbox row", () => {
    const payload = { slug: "acme", itemId: "chat:message-1", chatSessionId: "session-1", title: "Chat reply", body: "Done" };
    expect(parseNativeNotificationPayload(payload)).toEqual(payload);
    expect(parseNativeNotificationPayload({ ...payload, chatSessionId: "" })).toBeNull();
    expect(parseNativeNotificationPayload({ ...payload, chatSessionId: 7 })).toBeNull();
  });

  it("rejects malformed renderer payloads before native side effects", () => {
    expect(parseNativeNotificationPayload(null)).toBeNull();
    expect(
      parseNativeNotificationPayload({
        slug: "acme",
        itemId: "item-1",
        issueKey: "MUL-1",
        title: "New update",
      }),
    ).toBeNull();
  });

  it("accepts the complete bounded payload", () => {
    const payload = {
      slug: "acme",
      itemId: "item-1",
      issueKey: "MUL-1",
      title: "New update",
      body: "A comment was added",
    };
    expect(parseNativeNotificationPayload(payload)).toEqual(payload);
  });

  it("preserves empty optional routing/body fields from legacy events", () => {
    const payload = {
      slug: "",
      itemId: "item-1",
      issueKey: "MUL-1",
      title: "New update",
      body: "",
    };
    expect(parseNativeNotificationPayload(payload)).toEqual(payload);
  });
});

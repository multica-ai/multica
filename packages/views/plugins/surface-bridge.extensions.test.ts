import { beforeEach, describe, expect, it, vi } from "vitest";

const mockCall = vi.hoisted(() => vi.fn());
vi.mock("@multica/core/api", () => ({ api: { callPluginAction: mockCall } }));

import { createSurfaceBridge } from "./surface-bridge";

const TOKEN = "extension-bridge-proof";

function connectedBridge() {
  const bridge = createSurfaceBridge({ installationId: "installation-1", bridgeToken: TOKEN });
  const posted: unknown[] = [];
  const frame = { contentWindow: {} } as unknown as HTMLIFrameElement;
  const channel = new MessageChannel();
  channel.port2.onmessage = (event) => {
    if ((event.data as { kind?: string } | null)?.kind !== "theme") posted.push(event.data);
  };
  channel.port2.start();
  bridge.connect(frame, {});
  const event = new MessageEvent("message", {
    data: { type: "multica:plugin-bridge-connect", version: 2, challenge: TOKEN },
  });
  Object.defineProperty(event, "source", { value: frame.contentWindow, configurable: true });
  Object.defineProperty(event, "ports", { value: [channel.port1], configurable: true });
  window.dispatchEvent(event);
  return { bridge, port: channel.port2, posted };
}

describe("surface bridge extension paths", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    mockCall.mockResolvedValue({ items: [], has_more: false });
  });

  it("forwards canonical data, tasks, agents and members paths with their query strings", async () => {
    const { port } = connectedBridge();
    const paths = [
      "/data/tickets?limit=25&cursor=abc&status=open",
      "/data/tickets",
      "/data/tickets/record-1",
      "/tasks?issue_id=issue-1",
      "/tasks",
      "/agents",
      "/members",
    ];
    paths.forEach((path, index) => port.postMessage({ id: `r${index}`, kind: "action", method: "GET", path }));

    await vi.waitFor(() => expect(mockCall).toHaveBeenCalledTimes(paths.length));
    expect(mockCall.mock.calls.map(([, request]) => request.path)).toEqual(paths);
  });

  it("refuses traversal, fragments, and query strings on non-list routes", async () => {
    const { port, posted } = connectedBridge();
    const bad = [
      "/data/tickets/record-1?workspace_id=w2",
      "/data/tickets/..%2f..%2felsewhere",
      "/data/tickets?status=open#frag",
      "/tasks?issue_id=issue-1#frag",
      "/data/tickets/../../elsewhere",
      "/agents?limit=10",
      "/members/me",
    ];
    bad.forEach((path, index) => port.postMessage({ id: `bad${index}`, kind: "action", method: "GET", path }));
    await vi.waitFor(() => expect(posted).toHaveLength(bad.length));

    expect(mockCall).not.toHaveBeenCalled();
    for (const message of posted) expect(message).toMatchObject({ ok: false, status: 400 });
  });
});

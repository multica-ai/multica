import type { ReactNode } from "react";
import { act, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider, useQuery } from "@tanstack/react-query";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { toast } from "sonner";
import { api, SecondFactorCancelledError, setApiInstance } from "@multica/core/api";
import { ApiClient } from "@multica/core/api/client";
import { useModalStore } from "@multica/core/modals";
import { runVerificationOptions } from "@multica/core/run-verification";
import type { AgentRuntime, HeldRun, RunVerification } from "@multica/core/types";
import { memberListOptions } from "@multica/core/workspace/queries";
import { signInForTest } from "../test/session";
import { renderWithI18n } from "../test/i18n";
import { RunVerificationNotice } from "../inbox/components/run-verification-notice";
import { RunVerificationSection } from "../runtimes/components/run-verification-section";
import { HeldRunsModal } from "./held-runs-modal";
import { RunVerificationMark } from "./run-verification-mark";
import { SecondFactorPromptHost } from "./second-factor-prompt";

vi.mock("@multica/core/hooks", () => ({ useWorkspaceId: () => "workspace-1" }));
vi.mock("@multica/core/paths", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@multica/core/paths")>();
  return {
    ...actual,
    useCurrentWorkspace: () => ({ id: "workspace-1", slug: "acme" }),
    useWorkspacePaths: () => actual.paths.workspace("acme"),
  };
});
vi.mock("@multica/core/workspace/hooks", () => ({
  useActorName: () => ({ getActorName: (_type: string, id: string) => ({ "agent-1": "Atlas" })[id] ?? "Unknown" }),
}));
vi.mock("../common/actor-avatar", () => ({ ActorAvatar: () => null }));
vi.mock("../navigation", () => ({
  AppLink: ({ href, children, ...props }: { href: string; children?: ReactNode }) => (
    <a href={href} {...props}>
      {children}
    </a>
  ),
}));
vi.mock("../auth/passkey", async (importOriginal) => ({
  ...(await importOriginal<typeof import("../auth/passkey")>()),
  passkeysUsable: () => true,
}));
vi.mock("sonner", () => ({ toast: { success: vi.fn(), error: vi.fn() } }));

const TOTP_ON = {
  available: true, enabled: true, totp_available: true, totp_enabled: true, passkeys_available: false, passkeys: [],
};
const BOTH_ON = { ...TOTP_ON, passkeys_available: true, passkeys: [{ id: "passkey-1", name: "Laptop" }] };
/** An answer that comes once the dialog is open, as over a network. */
const later = (status: object) => new Promise<object>((resolve) => setTimeout(resolve, 50, status));
const run = (id: string, over: Partial<HeldRun> = {}): HeldRun => ({
  task_id: id, agent_id: "agent-1", runtime_id: "runtime-1",
  issue_id: `issue-${id}`, issue_identifier: `ACM-${id}`, issue_title: `Title ${id}`,
  chat_session_id: null, doc_id: null, autopilot: false, summary: "please look",
  created_at: "2026-06-01T10:00:00Z", expires_at: "2026-06-02T10:00:00Z", ...over,
});

/** The server: what it holds, what it was sent, and one right code. */
const server = {
  role: "member",
  /** How often it was asked what it holds. */
  reads: 0,
  twoFactor: TOTP_ON as object | Promise<object>,
  state: { available: true, machines: [], held_runs: [] } as RunVerification,
  requests: [] as { method: string; path: string; body: unknown; proof: { code: string } | null }[],
};

function respond(status: number, body?: unknown) {
  return new Response(body === undefined ? null : JSON.stringify(body), {
    status, headers: { "Content-Type": "application/json" },
  });
}

beforeEach(() => {
  server.role = "member";
  server.reads = 0;
  server.twoFactor = TOTP_ON;
  server.state = { available: true, machines: [], held_runs: [] };
  server.requests = [];
  vi.stubGlobal("fetch", vi.fn(async (url: string, init: RequestInit = {}) => {
    const { pathname } = new URL(url);
    const method = init.method ?? "GET";
    if (pathname === "/api/me/two-factor") return respond(200, await server.twoFactor);
    if (pathname === "/api/workspaces/workspace-1/members") {
      return respond(200, [{ id: "member-1", workspace_id: "workspace-1", user_id: "user-1", role: server.role }]);
    }
    if (pathname === "/api/run-verification") {
      server.reads += 1;
      return respond(200, server.state);
    }
    const header = (init.headers as Record<string, string>)["X-Second-Factor"];
    const proof = header ? JSON.parse(header) : null;
    server.requests.push({ method, path: pathname, body: init.body ? JSON.parse(init.body as string) : null, proof });
    const covered = server.state.machines.every((machine) => machine.verified_until);
    if (!proof && (method === "PUT" || (pathname.endsWith("/release") && !covered))) {
      return respond(403, { error: "verify", code: "second_factor_required" });
    }
    if (proof && proof.code !== "123456") return respond(401, { error: "wrong", code: "invalid_code" });
    return respond(204);
  }));
  setApiInstance(new ApiClient("https://api.example.test"));
  signInForTest();
  useModalStore.setState({ modal: null, data: null });
});
afterEach(() => {
  vi.unstubAllGlobals();
  vi.mocked(toast.error).mockClear();
});

function show(ui: ReactNode) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return renderWithI18n(<QueryClientProvider client={qc}>{ui}</QueryClientProvider>);
}
const typeCode = (code: string) => userEvent.type(screen.getByRole("textbox", { name: "Authenticator code" }), code);
const press = (name: string | RegExp) => userEvent.click(screen.getByRole("button", { name }));
/** `second` comes after `first` for a reader, and for the Tab key. */
const follows = (first: Element, second: Element) =>
  Boolean(first.compareDocumentPosition(second) & Node.DOCUMENT_POSITION_FOLLOWING);

describe("the second-step prompt", () => {
  const save = () => {
    let result!: Promise<unknown>;
    act(() => {
      result = api.setRunVerification("runtime-1", 1800).then(() => "saved", (err: unknown) => err);
    });
    return result;
  };

  it("asks, asks again after a wrong code, and sends the request with the right one", async () => {
    show(<SecondFactorPromptHost />);
    await waitFor(() => expect(server.requests).toHaveLength(0));
    const saved = save();
    await screen.findByRole("dialog");
    await screen.findByRole("textbox", { name: "Authenticator code" });
    await typeCode("000000");
    await press("Verify");
    await screen.findByText("That code didn't work. Try again.");
    // The input is handed back for the next try, from the button that was pressed.
    await waitFor(() => expect(screen.getByRole("textbox", { name: "Authenticator code" })).toHaveFocus());
    await typeCode("123456");
    await press("Verify");
    expect(await saved).toBe("saved");
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(server.requests.map((request) => request.proof?.code)).toEqual([undefined, "000000", "123456"]);
    expect(server.requests.at(-1)?.body).toEqual({ window_seconds: 1800 });
  });

  it("reads again what the viewer is verified for, since an answer can start that", async () => {
    const Reader = () => <>{useQuery(runVerificationOptions("workspace-1")).status}</>;
    show(
      <>
        <SecondFactorPromptHost />
        <Reader />
      </>,
    );
    await screen.findByText("success");
    const saved = save();
    await screen.findByRole("textbox", { name: "Authenticator code" });
    expect(server.reads).toBe(1);
    await typeCode("123456");
    await press("Verify");
    await saved;
    await waitFor(() => expect(server.reads).toBe(2));
  });

  it("gives the request up when it is closed", async () => {
    show(<SecondFactorPromptHost />);
    const saved = save();
    await screen.findByRole("dialog");
    await press("Cancel");
    expect(await saved).toBeInstanceOf(SecondFactorCancelledError);
    expect(server.requests).toHaveLength(1);
  });

  it("names the passkey, and hands it the focus instead of the other method", async () => {
    server.twoFactor = later(BOTH_ON);
    show(<SecondFactorPromptHost />);
    const saved = save();
    const passkey = await screen.findByRole("button", { name: "Continue with passkey" });
    await waitFor(() => expect(passkey).toHaveFocus());
    expect(screen.getByRole("dialog")).toHaveAccessibleDescription("Confirm with your passkey to continue.");

    // The method in use has the dialog's one solid button; the other comes
    // after it, under "or".
    const fallback = await screen.findByRole("button", { name: "Use your authenticator app" });
    expect(follows(passkey, screen.getByText("or"))).toBe(true);
    expect(follows(screen.getByText("or"), fallback)).toBe(true);

    await userEvent.click(fallback);
    expect(screen.getByRole("textbox", { name: "Authenticator code" })).toHaveFocus();
    const verify = screen.getByRole("button", { name: "Verify" });
    expect(verify).toBeDisabled();
    expect(follows(verify, screen.getByRole("button", { name: "Use a passkey" }))).toBe(true);

    await press("Use a passkey");
    expect(screen.getByRole("button", { name: "Continue with passkey" })).toHaveFocus();
    await press("Cancel");
    await saved;
  });

  it("sends an account without two-step verification to the settings", async () => {
    server.twoFactor = { ...TOTP_ON, enabled: false, totp_enabled: false };
    show(<SecondFactorPromptHost />);
    const saved = save();
    await screen.findByText("Turn on two-step verification for your account first.");
    expect(screen.getByRole("button", { name: "Open settings" })).toHaveAttribute("href", "/acme/settings");
    expect(screen.queryByRole("button", { name: "Verify" })).toBeNull();
    await press("Cancel");
    await saved;
  });
});

describe("the held runs dialog", () => {
  const unverified = [{ runtime_id: "runtime-1", window_seconds: 1800, verified_until: null }];
  const verified = [{ ...unverified[0]!, verified_until: "2999-01-01T00:00:00Z" }];
  const modal = (data: Record<string, unknown> | null, onClose = vi.fn()) => {
    show(<HeldRunsModal open onClose={onClose} data={data} />);
    return onClose;
  };

  it("starts only the run it was opened from unless more are checked", async () => {
    server.state = { available: true, machines: unverified, held_runs: [run("1"), run("2")] };
    const onClose = modal({ taskIds: ["2"] });
    expect(await screen.findByRole("checkbox", { name: "ACM-2 Title 2" })).toBeChecked();
    expect(screen.getByRole("checkbox", { name: "ACM-1 Title 1" })).not.toBeChecked();
    await screen.findByRole("textbox", { name: "Authenticator code" });
    await typeCode("123456");
    await press("Verify and start");
    await waitFor(() => expect(onClose).toHaveBeenCalled());
    expect(server.requests).toMatchObject([{ body: { task_ids: ["2"] }, proof: { code: "123456" } }]);
  });

  it("keeps the code input while no run is checked", async () => {
    server.state = { available: true, machines: unverified, held_runs: [run("1"), run("2")] };
    modal({ taskIds: ["2"] });
    await screen.findByRole("textbox", { name: "Authenticator code" });
    await userEvent.click(screen.getByRole("checkbox", { name: "ACM-2 Title 2" }));
    expect(screen.queryByRole("checkbox", { checked: true })).toBeNull();
    expect(screen.getByRole("textbox", { name: "Authenticator code" })).toBeVisible();
  });

  it("takes one click while an earlier verification still counts", async () => {
    server.state = { available: true, machines: verified, held_runs: [run("1"), run("2")] };
    const onClose = modal(null);
    await userEvent.click(await screen.findByRole("button", { name: "Start 2 runs" }));
    await waitFor(() => expect(onClose).toHaveBeenCalled());
    expect(server.requests).toMatchObject([{ body: { task_ids: ["1", "2"] }, proof: null }]);
  });

  it("hands the focus to the button that asks for the passkey", async () => {
    server.twoFactor = later(BOTH_ON);
    server.state = { available: true, machines: unverified, held_runs: [run("1")] };
    modal(null);
    const start = await screen.findByRole("button", { name: "Verify and start" });
    await waitFor(() => expect(start).toHaveFocus());
    expect(follows(start, screen.getByRole("button", { name: "Use your authenticator app" }))).toBe(true);
  });

  it("says whose run it is and what was asked, without the comment's markup", async () => {
    server.state = {
      available: true, machines: verified,
      held_runs: [run("1", { summary: "[@Atlas](mention://agent/agent-1) please look" })],
    };
    modal(null);
    await screen.findByText("Atlas · please look");
  });

  it("says so when nothing waits anymore", async () => {
    modal({ taskIds: ["gone"] });
    await screen.findByText("No runs are waiting anymore.");
  });
});

it("the inbox notice for runs without an issue opens everything that waits", async () => {
  show(<RunVerificationNotice />);
  await press("Verify");
  expect(useModalStore.getState()).toMatchObject({ modal: "held-runs", data: null });
});

// The server refuses it to guests, who see the mark too.
it.each([["member", 1], ["guest", 0]])("as a %s, asks what is held %i times", async (role, reads) => {
  server.role = role;
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  renderWithI18n(
    <QueryClientProvider client={qc}>
      <RunVerificationMark runtimeId="runtime-1" />
    </QueryClientProvider>,
  );
  await waitFor(() => expect(qc.getQueryData(memberListOptions("workspace-1").queryKey)).toBeDefined());
  await waitFor(() => expect(qc.isFetching()).toBe(0));
  expect(server.reads).toBe(reads);
});

describe("the machine setting", () => {
  const runtime = { id: "runtime-1", owner_id: "user-1" } as AgentRuntime;
  const machine = { runtime_id: "runtime-1", window_seconds: 1800, verified_until: null };
  const section = (owner = "user-1") =>
    show(
      <>
        <RunVerificationSection runtimes={[{ ...runtime, owner_id: owner }]} currentUserId="user-1" now={Date.now()} />
        <SecondFactorPromptHost />
      </>,
    );
  const answer = async () => {
    await screen.findByRole("textbox", { name: "Authenticator code" });
    await typeCode("123456");
    await press("Verify");
  };

  it("is not there on a server that does not offer it", async () => {
    server.state = { ...server.state, available: false };
    section();
    await act(async () => {});
    expect(screen.queryByText("Two-step verification")).toBeNull();
  });

  it("turns on for its owner, with a second step", async () => {
    section();
    await userEvent.click(await screen.findByRole("switch", { name: "Verify before runs start" }));
    server.state = { ...server.state, machines: [machine] };
    await answer();
    await waitFor(() => expect(screen.getByRole("switch")).toBeChecked());
    expect(server.requests.at(-1)).toMatchObject({
      method: "PUT", path: "/api/runtimes/runtime-1/run-verification", body: { window_seconds: 3600 },
    });
  });

  it("offers 1, 4 and 8 hours, and keeps another time that was saved", async () => {
    server.state = { ...server.state, machines: [machine] };
    section();
    await userEvent.click(await screen.findByRole("combobox", { name: "Ask again after" }));
    expect((await screen.findAllByRole("option")).map((option) => option.textContent)).toEqual([
      "30 minutes", "1 hour", "4 hours", "8 hours", "Custom...",
    ]);
  });

  it("stays off, without an error, when the second step is cancelled", async () => {
    section();
    await userEvent.click(await screen.findByRole("switch"));
    await screen.findByRole("dialog");
    await press("Cancel");
    await waitFor(() => expect(screen.getByRole("switch")).toBeEnabled());
    expect(screen.getByRole("switch")).not.toBeChecked();
    expect(toast.error).not.toHaveBeenCalled();
  });

  it("takes a custom time within the limits", async () => {
    server.state = { ...server.state, machines: [machine] };
    section();
    await userEvent.click(await screen.findByRole("combobox", { name: "Ask again after" }));
    await userEvent.click(await screen.findByRole("option", { name: "Custom..." }));
    const input = await screen.findByRole("spinbutton", { name: "Minutes (5-1440)" });
    await userEvent.type(input, "3{Enter}");
    expect(input).toBeInvalid();
    await userEvent.clear(input);
    await userEvent.type(input, "90{Enter}");
    await answer();
    await waitFor(() => expect(server.requests.at(-1)?.proof).not.toBeNull());
    expect(server.requests).toHaveLength(2);
    expect(server.requests.at(-1)?.body).toEqual({ window_seconds: 5400 });
  });

  it("shows other people that it is on, and lets them end their own verification", async () => {
    server.state = { ...server.state, machines: [{ ...machine, verified_until: "2999-01-01T00:00:00Z" }] };
    section("somebody-else");
    await screen.findByText("Required before runs start");
    expect(screen.queryByRole("switch")).toBeNull();
    expect(screen.queryByRole("combobox")).toBeNull();
    await press("End now");
    await waitFor(() =>
      expect(server.requests).toMatchObject([
        { method: "DELETE", path: "/api/runtimes/runtime-1/run-verification/grant" },
      ]),
    );
  });
});

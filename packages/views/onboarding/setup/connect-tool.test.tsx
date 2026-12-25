import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { I18nProvider } from "@multica/core/i18n/react";
import type { AgentRuntime, RuntimeTrial } from "@multica/core/types";
import enCommon from "../../locales/en/common.json";
import enOnboarding from "../../locales/en/onboarding.json";

const h = vi.hoisted(() => ({
  runtimes: [] as unknown[],
  trials: [] as unknown[],
  start: vi.fn(),
  mobile: false,
}));
vi.mock("@multica/core/api", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@multica/core/api")>()),
  api: {
    listRuntimes: async () => h.runtimes,
    listRuntimeTrials: async () => h.trials,
    startRuntimeTrial: h.start,
  },
}));
vi.mock("@multica/core/realtime", () => ({ useWSEvent: () => {} }));
vi.mock("@multica/ui/hooks/use-mobile", () => ({ useIsMobile: () => h.mobile }));

import { ConnectTool } from "./connect-tool";

const runtime = (id: string, provider: string, status = "online") =>
  ({ id, provider, status, name: `${provider} (lin-mac)`, runtime_mode: "local" }) as unknown as AgentRuntime;
const trial = (runtime_id: string, status: RuntimeTrial["status"], reason?: string): RuntimeTrial => ({
  runtime_id,
  task_id: "t",
  status,
  reason,
});

function setup(props: Partial<Parameters<typeof ConnectTool>[0]> = {}) {
  const onConnected = vi.fn();
  render(
    <I18nProvider locale="en" resources={{ en: { common: enCommon, onboarding: enOnboarding } }}>
      <QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}>
        <ConnectTool wsId="ws-1" web={false} onConnected={onConnected} {...props}>
          {({ title, description, body, footer, onSubmit }) => (
            <form onSubmit={(e) => { e.preventDefault(); onSubmit?.(); }}>
              <h1>{title}</h1>
              <p>{description}</p>
              {body}
              {footer}
            </form>
          )}
        </ConnectTool>
      </QueryClientProvider>
    </I18nProvider>,
  );
  return onConnected;
}

describe("ConnectTool", () => {
  beforeEach(() => {
    h.runtimes = [runtime("rt-1", "claude")];
    h.trials = [];
    h.mobile = false;
    h.start.mockReset();
  });
  afterEach(() => vi.useRealTimers());

  it("says the computer went offline instead of asking to install a tool again", async () => {
    setup();
    await screen.findByRole("button", { name: /Connect Claude/ });
    h.runtimes = [runtime("rt-1", "claude", "offline")];
    await screen.findByText("The computer is not connected", undefined, { timeout: 12000 });
    expect(screen.queryByText("Install an AI tool first")).toBeNull();
    h.runtimes = [runtime("rt-1", "claude")];
    await screen.findByRole("button", { name: /Connect Claude/ }, { timeout: 4000 });
  }, 20000);

  it("lets an installed tool through only after it has answered", async () => {
    h.start.mockResolvedValue(trial("rt-1", "running"));
    const onConnected = setup();
    fireEvent.click(await screen.findByRole("button", { name: /Connect Claude/ }));
    await screen.findByText(/Asking it for a short reply/);
    expect(onConnected).not.toHaveBeenCalled();
    h.trials = [trial("rt-1", "passed")];
    await waitFor(() => expect(onConnected).toHaveBeenCalledTimes(1), { timeout: 4000 });
  });

  it("stops at a tool that is not signed in, says how to, and offers the others", async () => {
    h.runtimes = [runtime("rt-1", "claude"), runtime("rt-2", "codex")];
    h.start.mockResolvedValue(trial("rt-1", "failed", "agent_error.provider_auth_or_access"));
    const onConnected = setup();
    fireEvent.click(await screen.findByRole("button", { name: /Connect Claude/ }));
    await screen.findByRole("heading", { name: /isn\u2019t signed in/ });
    expect(screen.getByText("claude")).toBeInTheDocument();
    expect(onConnected).not.toHaveBeenCalled();
    fireEvent.click(screen.getByRole("button", { name: "Use this" }));
    expect(await screen.findByRole("button", { name: /Connect Codex/ })).toBeInTheDocument();
  });

  it("retries after a failure and goes on once it works", async () => {
    h.start.mockResolvedValueOnce(trial("rt-1", "failed", "agent_error.provider_network"));
    const onConnected = setup();
    fireEvent.click(await screen.findByRole("button", { name: /Connect Claude/ }));
    await screen.findByText(/can\u2019t reach its model service/);
    h.start.mockResolvedValueOnce(trial("rt-1", "passed"));
    fireEvent.click(screen.getByRole("button", { name: /Try again/ }));
    await waitFor(() => expect(onConnected).toHaveBeenCalledTimes(1));
  });

  it("does not test again what has already answered", async () => {
    h.trials = [trial("rt-1", "passed")];
    const onConnected = setup();
    await screen.findByText("Claude Code");
    await act(async () => {});
    fireEvent.click(screen.getByRole("button", { name: /Connect Claude/ }));
    expect(onConnected).toHaveBeenCalled();
    expect(h.start).not.toHaveBeenCalled();
  });

  it("with nothing installed shows how to install, and offers no way past", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    h.runtimes = [];
    setup();
    await act(async () => void (await vi.advanceTimersByTimeAsync(6000)));
    expect(screen.getByText("Install an AI tool first")).toBeInTheDocument();
    expect(screen.getByRole("status")).toHaveTextContent("Continues by itself once installed");
    expect(screen.queryByRole("button", { name: /skip/i })).toBeNull();
  });

  it("in a browser asks for a computer, and on a phone explains why", async () => {

    h.runtimes = [runtime("rt-1", "claude", "offline")];
    h.mobile = true;
    setup({ web: true, runtimeInstructions: <div /> });
    await screen.findByText("You\u2019ll need a computer for this");
    expect(screen.getByText("You\u2019ll need a computer for this")).toBeInTheDocument();
  });
});

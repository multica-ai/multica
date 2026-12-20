// @vitest-environment jsdom
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { api, type RuntimeRestart } from "@multica/core/api";
import type { AgentRuntime } from "@multica/core/types";
import { I18nProvider } from "@multica/core/i18n/react";
import { copyText } from "@multica/ui/lib/clipboard";
import common from "../../locales/en/common.json";
import runtimes from "../../locales/en/runtimes.json";
import { CliRestartSection, cliRestartRuntime } from "./cli-restart-section";
import type { RuntimeMachine } from "./runtime-machines";

vi.mock("@multica/core/api", async (original) => ({
  ...(await original<typeof import("@multica/core/api")>()),
  api: { runtimeRestart: vi.fn() },
}));
vi.mock("@multica/ui/lib/clipboard", () => ({ copyText: vi.fn() }));

const request = vi.mocked(api.runtimeRestart);
const runtime = {
  id: "runtime",
  workspace_id: "ws",
  owner_id: "user",
  daemon_id: "mac",
  runtime_mode: "local",
  metadata: {},
  status: "online",
} as AgentRuntime;
const instance = { id: "a".repeat(32), profile: "work", pid: 123, active_tasks: 2 };
const base = { instance, ambiguous: false, operation: null };
const queued = {
  id: "b".repeat(32),
  source: instance,
  status: "queued" as const,
  updated_at: new Date().toISOString(),
};
function show(snapshot: RuntimeRestart | null) {
  request.mockResolvedValue(snapshot);
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  render(
    <QueryClientProvider client={client}>
      <I18nProvider locale="en" resources={{ en: { common, runtimes } }}>
        <CliRestartSection runtime={runtime} name="Studio Mac">
          {null}
        </CliRestartSection>
      </I18nProvider>
    </QueryClientProvider>,
  );
}
const button = (name: string) => screen.findByRole("button", { name });
afterEach(() => {
  cleanup();
  vi.resetAllMocks();
});

describe("CLI restart", () => {
  it("limits controls to the owner of a local CLI machine", () => {
    const machine = { mode: "local", runtimes: [runtime] } as RuntimeMachine;
    expect(cliRestartRuntime(machine, "user")).toBe(runtime);
    expect(cliRestartRuntime(machine, "admin")).toBeNull();
    expect(cliRestartRuntime({ ...machine, launchedBy: "desktop" }, "user")).toBeNull();
    expect(cliRestartRuntime({ ...machine, mode: "cloud" }, "user")).toBeNull();
    expect(
      cliRestartRuntime(
        { ...machine, runtimes: [{ ...runtime, provider: "qoder_cloud" }] },
        "user",
      ),
    ).toBeNull();
  });

  it("shows only the terminal guide if the server has no restart capability", async () => {
    show(null);
    expect(await button("Restart in terminal...")).toBeEnabled();
    expect(screen.queryByRole("button", { name: "Restart CLI..." })).toBeNull();
    expect(request).toHaveBeenCalledTimes(1);
  });

  it("keeps preflight failure distinct from a successful reconnect", async () => {
    show({ ...base, operation: { ...queued, status: "preflight_failed" } });
    expect(await screen.findByText(/original process is still running/)).toBeInTheDocument();
    expect(screen.queryByText(/Reconnected/)).toBeNull();
    fireEvent.click(await button("View commands"));
    expect(await screen.findByDisplayValue(instance.profile)).toBeInTheDocument();
    expect(request).toHaveBeenCalledTimes(1);
  });

  it("confirms the displayed process, queues and cancels by operation ID", async () => {
    show(base);
    const open = await button("Restart CLI...");
    await waitFor(() => expect(open).toBeEnabled());
    fireEvent.click(open);
    expect(await screen.findByText(/All workspaces/)).toHaveTextContent("work (PID 123)");
    expect(request).toHaveBeenCalledTimes(1);
    request.mockResolvedValue({ ...base, operation: queued });
    fireEvent.click(await button("Restart when idle"));
    const cancel = await button("Cancel restart");
    await waitFor(() => expect(cancel).toBeEnabled());
    expect(request).toHaveBeenCalledWith(runtime.id, { instance_id: instance.id, previous_id: "" });
    request.mockResolvedValue({ ...base, operation: { ...queued, status: "cancelled" } });
    fireEvent.click(cancel);
    expect(await screen.findByText("Restart cancelled.")).toBeInTheDocument();
    expect(request).toHaveBeenCalledWith(runtime.id, { cancel: queued.id });
  });

  it("checks an uncertain result without posting another request or trusting the original boot", async () => {
    show({
      ...base,
      operation: { ...queued, status: "restarting", updated_at: "2020-01-01T00:00:00Z" },
    });
    const check = await button("Check status");
    const operation = {
      ...queued,
      status: "completed" as const,
      successor: instance,
      registration: { registered: 2, failed: ["Runner"], fallback: ["Router"], incomplete: false },
    };
    request.mockResolvedValue({ ...base, operation });
    fireEvent.click(check);
    await waitFor(() => expect(request).toHaveBeenCalledTimes(2));
    await waitFor(() => expect(check).toBeEnabled());
    expect(screen.queryByText(/Reconnected/)).toBeNull();
    request.mockResolvedValue({
      ...base,
      operation: { ...operation, successor: { ...instance, id: "c".repeat(32), pid: 456 } },
    });
    fireEvent.click(check);
    fireEvent.click(await button("Restart details"));
    expect(await screen.findByText(/Registration failed for Runner/)).toBeInTheDocument();
    expect(screen.getByText(/Router used a fallback/)).toBeInTheDocument();
    expect(screen.getByText(/123 → 456/)).toBeInTheDocument();
    expect(request.mock.calls.every((args) => args.length === 1)).toBe(true);
  });

  it("offers terminal guidance only on an ambiguous machine and never interpolates unsafe profiles", async () => {
    show({ ...base, ambiguous: true });
    fireEvent.click(await button("Restart in terminal..."));
    const commands = await button("View commands");
    expect(commands).toBeDisabled();
    fireEvent.click(await button("Named profile"));
    const input = screen.getByRole("textbox");
    fireEvent.change(input, { target: { value: "work; echo nope" } });
    expect(commands).toBeDisabled();
    fireEvent.change(input, { target: { value: "team-A" } });
    fireEvent.click(commands);
    expect(
      await screen.findByText("multica daemon status --profile team-A --output json"),
    ).toBeInTheDocument();
    vi.mocked(copyText).mockResolvedValue(false);
    fireEvent.click(await button("Copy multica daemon restart --profile team-A"));
    expect(await screen.findByText(/copy it manually/)).toBeInTheDocument();
    fireEvent.click(await button("Back"));
    fireEvent.click(await button("Default profile"));
    fireEvent.click(await button("View commands"));
    expect(await screen.findByText("multica daemon restart")).toBeInTheDocument();
    expect(request).toHaveBeenCalledTimes(1);
  });
});

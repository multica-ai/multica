import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import enAuth from "@multica/views/locales/en/auth.json";
import { DEFAULT_RUNTIME_CONFIG } from "../../../shared/runtime-config";

const switchServer = vi.hoisted(() => vi.fn());
vi.mock("../platform/switch-server", () => ({ switchServer }));
vi.mock("@tanstack/react-query", () => ({ useQueryClient: () => ({}) }));
vi.mock("@multica/views/i18n", () => ({
  useT: () => ({
    t: (select: (r: typeof enAuth) => string, vars: Record<string, string> = {}) =>
      select(enAuth).replace(/\{\{(\w+)\}\}/g, (_, key: string) => vars[key] ?? ""),
  }),
}));

import { ServerPicker } from "./server-picker";

const copy = enAuth.desktop.server;
const testServer = vi.fn();

function openPicker(config = DEFAULT_RUNTIME_CONFIG) {
  Object.defineProperty(window, "desktopAPI", {
    configurable: true,
    value: { runtimeConfig: { ok: true, config }, testServer },
  });
  render(<ServerPicker />);
  fireEvent.click(screen.getByRole("button", { name: copy.change }));
}

function enterAddress(value: string) {
  fireEvent.click(screen.getByRole("tab", { name: copy.self_hosted }));
  fireEvent.change(screen.getByLabelText(copy.address), { target: { value } });
}

const click = (name: string) => fireEvent.click(screen.getByRole("button", { name }));

describe("ServerPicker", () => {
  beforeEach(() => {
    testServer.mockReset();
    switchServer.mockReset().mockResolvedValue({ ok: true });
  });

  it("names the server in use", () => {
    openPicker({
      schemaVersion: 1,
      apiUrl: "http://localhost:8080",
      wsUrl: "ws://localhost:8080/ws",
      appUrl: "http://localhost:3000",
    });
    expect(screen.getByText(/Server: localhost:8080/)).toBeInTheDocument();
    expect(screen.getByLabelText(copy.address)).toHaveValue("http://localhost:8080");
  });

  it("tests an address without switching to it", async () => {
    testServer.mockResolvedValue({
      ok: true,
      apiUrl: "http://localhost:8080",
      appUrl: "http://localhost:3000",
      appUrlCertain: true,
    });
    openPicker();
    enterAddress("localhost:8080");
    click(copy.test);

    expect(await screen.findByRole("status")).toHaveTextContent(
      "Connected to http://localhost:8080",
    );
    expect(testServer).toHaveBeenCalledWith("localhost:8080");
    expect(switchServer).not.toHaveBeenCalled();

    // A result describes the address it was for, not the next one typed.
    fireEvent.change(screen.getByLabelText(copy.address), {
      target: { value: "localhost:9999" },
    });
    expect(screen.queryByRole("status")).not.toBeInTheDocument();
  });

  it("explains a failed test and does not switch", async () => {
    testServer.mockResolvedValue({ ok: false, reason: "unreachable" });
    openPicker();
    enterAddress("localhost:1");
    click(copy.use);

    expect(await screen.findByRole("alert")).toHaveTextContent(copy.errors.unreachable);
    expect(switchServer).not.toHaveBeenCalled();
  });

  it("switches in one step when the server announced its web address", async () => {
    testServer.mockResolvedValue({
      ok: true,
      apiUrl: "http://localhost:8080",
      appUrl: "http://localhost:3000",
      appUrlCertain: true,
    });
    openPicker();
    enterAddress("localhost:8080");
    click(copy.use);

    await waitFor(() =>
      expect(switchServer).toHaveBeenCalledWith(
        {
          kind: "custom",
          apiUrl: "http://localhost:8080",
          appUrl: "http://localhost:3000",
        },
        expect.anything(),
      ),
    );
  });

  it("asks to confirm a guessed web address, and uses the correction", async () => {
    testServer.mockResolvedValue({
      ok: true,
      apiUrl: "http://192.168.1.20:8080",
      appUrl: "http://192.168.1.20:3000",
      appUrlCertain: false,
    });
    openPicker();
    enterAddress("192.168.1.20:8080");
    click(copy.use);

    const web = await screen.findByLabelText(copy.web_address);
    expect(web).toHaveValue("http://192.168.1.20:3000");
    expect(switchServer).not.toHaveBeenCalled();

    fireEvent.change(web, { target: { value: "http://192.168.1.20:4000" } });
    click(copy.use);
    await waitFor(() =>
      expect(switchServer).toHaveBeenCalledWith(
        expect.objectContaining({ appUrl: "http://192.168.1.20:4000" }),
        expect.anything(),
      ),
    );
  });

  it("shows why the choice could not be applied", async () => {
    switchServer.mockResolvedValue({ ok: false, reason: "save_failed" });
    openPicker({ ...DEFAULT_RUNTIME_CONFIG, apiUrl: "http://localhost:8080" });
    fireEvent.click(screen.getByRole("tab", { name: copy.cloud }));
    click(copy.use);

    expect(await screen.findByRole("alert")).toHaveTextContent(copy.errors.save_failed);
    expect(switchServer).toHaveBeenCalledWith({ kind: "cloud" }, expect.anything());
  });
});

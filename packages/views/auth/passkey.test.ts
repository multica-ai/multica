import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

// The library that talks to WebAuthn is replaced: nothing here reaches a
// real authenticator.
const mockBrowserSupportsWebAuthn = vi.hoisted(() => vi.fn());
const mockStartRegistration = vi.hoisted(() => vi.fn());
const mockStartAuthentication = vi.hoisted(() => vi.fn());
vi.mock("@simplewebauthn/browser", () => ({
  browserSupportsWebAuthn: mockBrowserSupportsWebAuthn,
  startRegistration: mockStartRegistration,
  startAuthentication: mockStartAuthentication,
}));

import {
  createPasskey,
  getPasskey,
  isPasskeyAlreadyOnDevice,
  isPasskeyPromptDismissed,
  passkeysUsable,
} from "./passkey";

const named = (name: string) => Object.assign(new Error(name), { name });

// Vitest exposes the jsdom instance, which is the supported way to change
// the page's address, origin included.
const dom = (globalThis as unknown as { jsdom: { reconfigure(options: { url: string }): void } }).jsdom;
const startUrl = window.location.href;

function visit(url: string) {
  dom.reconfigure({ url });
}

describe("passkeysUsable", () => {
  beforeEach(() => {
    mockBrowserSupportsWebAuthn.mockReturnValue(true);
  });
  afterEach(() => {
    visit(startUrl);
    mockBrowserSupportsWebAuthn.mockReset();
    delete (window as { desktopAPI?: unknown }).desktopAPI;
  });

  it.each(["https://app.example.test/settings", "http://localhost:3000/login"])(
    "is true on %s in a browser with WebAuthn",
    (url) => {
      visit(url);
      expect(passkeysUsable()).toBe(true);
    },
  );

  it.each(["http://app.example.test/login", "http://192.168.1.20:3000/login", "file:///index.html"])(
    "is false on %s, which is not an origin a passkey can be bound to",
    (url) => {
      visit(url);
      expect(passkeysUsable()).toBe(false);
      expect(mockBrowserSupportsWebAuthn).not.toHaveBeenCalled();
    },
  );

  it("is false in a browser without WebAuthn", () => {
    visit("https://app.example.test/settings");
    mockBrowserSupportsWebAuthn.mockReturnValue(false);
    expect(passkeysUsable()).toBe(false);
  });

  it("is false inside the Desktop app, whatever its window is served from", () => {
    visit("http://localhost:5173/");
    (window as { desktopAPI?: unknown }).desktopAPI = {};
    expect(passkeysUsable()).toBe(false);
  });
});

describe("the browser's prompt", () => {
  const options = { challenge: "abc", rpId: "example.test" };

  beforeEach(() => {
    mockStartRegistration.mockReset();
    mockStartAuthentication.mockReset();
  });

  it("creates a passkey from the server's options and returns the browser's answer", async () => {
    const answer = { id: "credential-1", type: "public-key" };
    mockStartRegistration.mockResolvedValue(answer);

    expect(await createPasskey(options)).toBe(answer);
    expect(mockStartRegistration).toHaveBeenCalledWith({ optionsJSON: options });
  });

  it("asks for a passkey the account has and returns the browser's answer", async () => {
    const answer = { id: "credential-1", type: "public-key" };
    mockStartAuthentication.mockResolvedValue(answer);

    expect(await getPasskey(options)).toBe(answer);
    expect(mockStartAuthentication).toHaveBeenCalledWith({ optionsJSON: options });
  });

  it("tells a prompt that was closed or timed out from a real failure", async () => {
    mockStartAuthentication.mockRejectedValue(named("NotAllowedError"));
    const err = await getPasskey(options).catch((e: unknown) => e);

    expect(isPasskeyPromptDismissed(err)).toBe(true);
    expect(isPasskeyPromptDismissed(named("AbortError"))).toBe(true);
    expect(isPasskeyPromptDismissed(named("SecurityError"))).toBe(false);
    expect(isPasskeyPromptDismissed("NotAllowedError")).toBe(false);
  });

  it("recognizes a device that already holds a passkey for the account", () => {
    expect(isPasskeyAlreadyOnDevice(named("InvalidStateError"))).toBe(true);
    expect(isPasskeyAlreadyOnDevice(named("NotAllowedError"))).toBe(false);
  });
});

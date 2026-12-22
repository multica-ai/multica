import { act, cleanup, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { PagePreview } from "./page-preview";

const { t } = vi.hoisted(() => ({ t: () => "Preview" }));
vi.mock("@multica/views/i18n", () => ({ useT: () => ({ t }) }));
vi.mock("./annotation-tray", () => ({ AnnotationTray: () => null }));

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
});

function setup() {
  let ready = false;
  const executeJavaScript = vi.fn(() => {
    if (!ready) throw new Error("Guest is not ready");
    return Promise.resolve();
  });
  const methods = {
    executeJavaScript,
    canGoBack: vi.fn(() => true),
    canGoForward: vi.fn(() => true),
    getURL: vi.fn(() => "http://localhost:4179/"),
    stop: vi.fn(),
    reload: vi.fn(),
    goBack: vi.fn(),
    goForward: vi.fn(),
  };
  const originals = new Map<string, PropertyDescriptor | undefined>();
  for (const [name, value] of Object.entries(methods)) {
    originals.set(name, Object.getOwnPropertyDescriptor(HTMLElement.prototype, name));
    Object.defineProperty(HTMLElement.prototype, name, { configurable: true, value });
  }
  const view = render(<PagePreview tabId="ready-test" issueId="issue1" />);
  const input = screen.getByRole("textbox");
  fireEvent.change(input, { target: { value: "http://localhost:4179/" } });
  fireEvent.submit(input.closest("form")!);
  const guest = view.container.querySelector("webview")!;
  return {
    ...view,
    guest,
    methods,
    domReady() {
      ready = true;
      fireEvent(guest, new Event("dom-ready"));
    },
    navigate() {
      ready = false;
      fireEvent(guest, Object.assign(new Event("did-start-navigation"), {
        url: "http://localhost:4179/next", isMainFrame: true, isInPlace: false,
      }));
    },
    restore() {
      for (const [name, descriptor] of originals) {
        if (descriptor) Object.defineProperty(HTMLElement.prototype, name, descriptor);
        else Reflect.deleteProperty(HTMLElement.prototype, name);
      }
    },
  };
}

describe("PagePreview guest readiness", () => {
  it("waits for dom-ready on first load and again during navigation", async () => {
    const guest = setup();
    try {
      expect(guest.methods.executeJavaScript).not.toHaveBeenCalled();
      expect(screen.getAllByRole("button")[2]).toBeDisabled();
      expect(screen.getAllByRole("button")[3]).toBeDisabled();
      fireEvent(guest.guest, new Event("did-navigate"));
      expect(guest.methods.getURL).not.toHaveBeenCalled();
      guest.domReady();
      expect(guest.methods.executeJavaScript).toHaveBeenCalledTimes(2);
      expect(screen.getAllByRole("button")[2]).toBeEnabled();
      fireEvent.submit(screen.getByRole("textbox").closest("form")!);
      expect(screen.getAllByRole("button")[2]).toBeEnabled();
      await act(async () => fireEvent.click(screen.getAllByRole("button")[3]));
      expect(guest.methods.executeJavaScript).toHaveBeenCalledWith(
        "window.__multicaGrab && window.__multicaGrab.arm()",
      );
      guest.methods.executeJavaScript.mockClear();
      guest.navigate();
      fireEvent(guest.guest, new Event("did-navigate"));
      fireEvent.click(screen.getAllByRole("button")[2]);
      expect(guest.methods.executeJavaScript).not.toHaveBeenCalled();
      expect(guest.methods.reload).not.toHaveBeenCalled();
      await act(async () => guest.domReady());
      expect(guest.methods.executeJavaScript).toHaveBeenCalledWith(
        "window.__multicaGrab && window.__multicaGrab.arm()",
      );
      guest.navigate();
      guest.methods.executeJavaScript.mockClear();
      guest.unmount();
      expect(guest.methods.executeJavaScript).not.toHaveBeenCalled();
    } finally {
      guest.unmount();
      guest.restore();
    }
  });

  it.each(["throw", "reject"] as const)("silences disarm %s during effect cleanup", async (failure) => {
    const guest = setup();
    try {
      guest.domReady();
      await act(async () => fireEvent.click(screen.getAllByRole("button")[3]));
      guest.methods.executeJavaScript.mockImplementation(() => {
        if (failure === "throw") throw new Error("Detached");
        return Promise.reject(new Error("Detached"));
      });
      await act(async () => fireEvent.click(screen.getAllByRole("button")[3]));
      expect(screen.getByRole("textbox")).toBeInTheDocument();
      await act(async () => guest.unmount());
    } finally {
      guest.unmount();
      guest.restore();
    }
  });
});

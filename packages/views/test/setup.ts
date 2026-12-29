// The type-only import keeps jest-dom's matcher types for every suite; the
// runtime module is loaded only where there is a DOM for it to assert on.
import type {} from "@testing-library/jest-dom/vitest";
import "@multica/vitest-setup/web-storage";
import {
  setServerPriceResolverForTest,
  type ModelPricingTier,
} from "@multica/core/runtimes/server-pricing-store";
import serverPricesFixture from "../runtimes/test-fixtures/server-prices.json";

// Seed the server pricing cache from the Go-verified fixture so view and
// utility tests resolve known models synchronously without network calls.
// Individual tests can override this via `setServerPriceResolverForTest`.
const fixtureVendor = serverPricesFixture.vendor as Record<string, ModelPricingTier>;
const fixtureScoped = serverPricesFixture.scoped as Record<string, ModelPricingTier | null>;

export function installDefaultServerPriceResolver(): void {
  setServerPriceResolverForTest((provider, model) => {
    const p = provider.trim().toLowerCase();
    const m = model.trim().toLowerCase();
    if (p) {
      const scopedKey = `${p}/${m}`;
      if (Object.hasOwn(fixtureScoped, scopedKey)) {
        return fixtureScoped[scopedKey] ?? null;
      }
      if (p === "cursor") return null;
    }
    return fixtureVendor[m] ?? null;
  });
}

installDefaultServerPriceResolver();

if (typeof window !== "undefined") {
  await import("@testing-library/jest-dom/vitest");
}

// Everything below patches gaps in jsdom. Pure-logic suites opt out of jsdom
// with `// @vitest-environment node` and share this file, so there is no DOM to
// patch there — bail out rather than guard each stub.
if (typeof window !== "undefined") {
  // jsdom doesn't provide matchMedia; useIsMobile() relies on it.
  if (typeof window.matchMedia !== "function") {
    window.matchMedia = (query: string) =>
      ({
        matches: false,
        media: query,
        onchange: null,
        addListener: () => {},
        removeListener: () => {},
        addEventListener: () => {},
        removeEventListener: () => {},
        dispatchEvent: () => false,
      }) as MediaQueryList;
  }

  // jsdom doesn't provide ResizeObserver; stub it so components that rely on it
  // (e.g. input-otp) can render in tests.
  if (typeof globalThis.ResizeObserver === "undefined") {
    globalThis.ResizeObserver = class ResizeObserver {
      observe() {}
      unobserve() {}
      disconnect() {}
    } as unknown as typeof ResizeObserver;
  }

  // vmThreads runs jsdom inside its own VM context without Node's global
  // PerformanceObserver; stub it so diagnostics listeners can probe supportedEntryTypes.
  if (typeof globalThis.PerformanceObserver === "undefined") {
    globalThis.PerformanceObserver = class PerformanceObserver {
      static supportedEntryTypes: readonly string[] = [];
      observe() {}
      disconnect() {}
      takeRecords() {
        return [];
      }
    } as unknown as typeof PerformanceObserver;
  }

  // jsdom doesn't implement elementFromPoint; input-otp uses it internally.
  if (typeof document.elementFromPoint !== "function") {
    document.elementFromPoint = () => null;
  }

  // jsdom has no layout, so it doesn't implement scrollIntoView; list components
  // that keep a keyboard cursor in view (e.g. the thread navigator) call it.
  if (typeof Element.prototype.scrollIntoView !== "function") {
    Element.prototype.scrollIntoView = () => {};
  }

  // jsdom doesn't implement Range geometry. ProseMirror's post-dispatch
  // scrollToSelection measures the caret through coordsAtPos, which calls these
  // on a text Range, so any test that types into an editor would throw.
  // Return an empty layout; tests that need real geometry override them.
  if (typeof Range.prototype.getClientRects !== "function") {
    Range.prototype.getClientRects = () =>
      ({ length: 0, item: () => null, [Symbol.iterator]: function* () {} }) as unknown as DOMRectList;
  }
  if (typeof Range.prototype.getBoundingClientRect !== "function") {
    Range.prototype.getBoundingClientRect = () => new DOMRect(0, 0, 0, 0);
  }
}

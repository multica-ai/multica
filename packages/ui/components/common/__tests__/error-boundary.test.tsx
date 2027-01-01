import { render, screen } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import {
  ErrorBoundary,
  isChunkLoadError,
  reloadOnceForStaleChunk,
} from "../error-boundary";

vi.mock("react-i18next", () => ({
  useTranslation: () => ({
    t: (selector: (resource: unknown) => string) =>
      selector({
        error_boundary: {
          title: "Something went wrong displaying this section.",
          description: "An unexpected error occurred.",
          try_again: "Try again",
          chunk_description:
            "This part of the page could not be loaded. Reload the page and try again.",
          reload: "Reload",
        },
      }),
  }),
}));

const PROD_CHUNK_ERROR_MESSAGE =
  "Failed to load chunk /_next/static/chunks/1a2b3c4d5e6f.js from module 4219";

function chunkError(message = PROD_CHUNK_ERROR_MESSAGE) {
  const error = new Error(message);
  error.name = "ChunkLoadError";
  return error;
}

function Boom({ error }: { error: Error }): never {
  throw error;
}

const reload = vi.fn();

function stubReload() {
  reload.mockReset();
  Object.defineProperty(window, "location", {
    configurable: true,
    value: { ...window.location, reload },
  });
}

afterEach(() => {
  sessionStorage.clear();
  vi.useRealTimers();
  vi.restoreAllMocks();
});

describe("isChunkLoadError", () => {
  it("recognizes chunk load failures", () => {
    expect(isChunkLoadError(chunkError())).toBe(true);
    expect(
      isChunkLoadError(
        new Error(
          "Failed to fetch dynamically imported module: /_next/static/chunks/1a2b3c4d5e6f.js",
        ),
      ),
    ).toBe(true);
    expect(isChunkLoadError(new Error("Importing a module script failed."))).toBe(true);
    expect(isChunkLoadError(new Error("Loading CSS chunk 9 failed."))).toBe(true);
  });

  it("ignores unrelated errors", () => {
    expect(isChunkLoadError(new Error("boom"))).toBe(false);
    expect(isChunkLoadError(null)).toBe(false);
  });
});

describe("reloadOnceForStaleChunk", () => {
  it("reloads once and stays on the error screen when the same chunk fails again after a slow load", () => {
    vi.useFakeTimers();
    stubReload();
    const error = chunkError();

    expect(reloadOnceForStaleChunk(error)).toBe(true);
    expect(reload).toHaveBeenCalledTimes(1);

    vi.advanceTimersByTime(60_000);
    expect(reloadOnceForStaleChunk(chunkError())).toBe(false);
    expect(reload).toHaveBeenCalledTimes(1);
  });

  it("allows an automatic reload for a different chunk error from a later deploy", () => {
    stubReload();

    expect(reloadOnceForStaleChunk(chunkError())).toBe(true);
    expect(reload).toHaveBeenCalledTimes(1);

    const laterDeployError = chunkError(
      "Failed to load chunk /_next/static/chunks/9f8e7d6c5b4a.js from module 4219",
    );
    expect(reloadOnceForStaleChunk(laterDeployError)).toBe(true);
    expect(reload).toHaveBeenCalledTimes(2);
  });

  it("does not reload automatically when reading sessionStorage throws", () => {
    stubReload();
    vi.spyOn(Storage.prototype, "getItem").mockImplementation(() => {
      throw new DOMException("Storage unavailable", "SecurityError");
    });

    expect(reloadOnceForStaleChunk(chunkError())).toBe(false);
    expect(reload).not.toHaveBeenCalled();
  });

  it("does not reload automatically when writing sessionStorage throws", () => {
    stubReload();
    vi.spyOn(Storage.prototype, "setItem").mockImplementation(() => {
      throw new DOMException("Quota exceeded", "QuotaExceededError");
    });

    expect(reloadOnceForStaleChunk(chunkError())).toBe(false);
    expect(reload).not.toHaveBeenCalled();
  });
});

describe("ErrorBoundary chunk fallback", () => {
  it("shows a readable message and reloads on the button without reloading automatically", () => {
    stubReload();
    const spy = vi.spyOn(console, "error").mockImplementation(() => {});
    render(
      <ErrorBoundary>
        <Boom error={chunkError()} />
      </ErrorBoundary>,
    );
    expect(
      screen.getByText(
        "This part of the page could not be loaded. Reload the page and try again.",
      ),
    ).toBeInTheDocument();
    expect(screen.queryByText(/Failed to load chunk/)).not.toBeInTheDocument();
    expect(reload).not.toHaveBeenCalled();
    screen.getByRole("button", { name: "Reload" }).click();
    expect(reload).toHaveBeenCalledTimes(1);
    spy.mockRestore();
  });

  it("keeps Try again for ordinary section errors", () => {
    stubReload();
    const spy = vi.spyOn(console, "error").mockImplementation(() => {});
    render(
      <ErrorBoundary>
        <Boom error={new Error("render exploded")} />
      </ErrorBoundary>,
    );
    expect(screen.getByText("render exploded")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Try again" })).toBeInTheDocument();
    spy.mockRestore();
  });
});

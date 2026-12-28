import { render, screen } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import {
  CHUNK_RELOAD_COOLDOWN_MS,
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
          chunk_description: "This part of the page could not be loaded. Reload to get the latest version.",
          reload: "Reload",
        },
      }),
  }),
}));

function chunkError(message = "Loading chunk 123 failed.") {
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
  vi.restoreAllMocks();
});

describe("isChunkLoadError", () => {
  it("recognizes chunk load failures", () => {
    expect(isChunkLoadError(chunkError())).toBe(true);
    expect(isChunkLoadError(new Error("Failed to fetch dynamically imported module: /_next/static/chunk.js"))).toBe(true);
    expect(isChunkLoadError(new Error("Importing a module script failed."))).toBe(true);
    expect(isChunkLoadError(new Error("Loading CSS chunk 9 failed."))).toBe(true);
  });

  it("ignores unrelated errors", () => {
    expect(isChunkLoadError(new Error("boom"))).toBe(false);
    expect(isChunkLoadError(null)).toBe(false);
  });
});

describe("reloadOnceForStaleChunk", () => {
  it("reloads once and skips a second reload inside the cooldown", () => {
    stubReload();
    expect(reloadOnceForStaleChunk(1_000)).toBe(true);
    expect(reload).toHaveBeenCalledTimes(1);
    expect(reloadOnceForStaleChunk(1_000 + CHUNK_RELOAD_COOLDOWN_MS - 1)).toBe(false);
    expect(reload).toHaveBeenCalledTimes(1);
    expect(reloadOnceForStaleChunk(1_000 + CHUNK_RELOAD_COOLDOWN_MS)).toBe(true);
    expect(reload).toHaveBeenCalledTimes(2);
  });
});

describe("ErrorBoundary chunk fallback", () => {
  it("shows a readable message and reloads on the button without reloading automatically", () => {
    stubReload();
    const spy = vi.spyOn(console, "error").mockImplementation(() => {});
    render(
      <ErrorBoundary>
        <Boom error={chunkError("Loading chunk app/due-date failed.")} />
      </ErrorBoundary>,
    );
    expect(screen.getByText("This part of the page could not be loaded. Reload to get the latest version.")).toBeInTheDocument();
    expect(screen.queryByText(/Loading chunk/)).not.toBeInTheDocument();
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

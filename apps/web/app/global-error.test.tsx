// @vitest-environment jsdom

import { act } from "react";
import { hydrateRoot, type Root } from "react-dom/client";
import { renderToString } from "react-dom/server";
import { afterEach, describe, expect, it, vi } from "vitest";
import { LOCALE_COOKIE } from "@multica/core/i18n";
import { resolveEmergencyLocale } from "./emergency-locale";
import GlobalError from "./global-error";

vi.mock("@multica/core/analytics", () => ({
  captureException: vi.fn(),
}));

function setBrowserLanguages(languages: string[]) {
  Object.defineProperty(window.navigator, "languages", {
    configurable: true,
    value: languages,
  });
}

function resetDocument() {
  document.open();
  document.write("<!doctype html><html><head></head><body></body></html>");
  document.close();
}

let hydratedRoot: Root | undefined;

async function hydrateGlobalError(documentLanguage: string) {
  const reset = vi.fn();
  const onRecoverableError = vi.fn();
  const element = <GlobalError error={new Error("boom")} reset={reset} />;

  document.open();
  document.write(`<!doctype html>${renderToString(element)}`);
  document.close();
  document.documentElement.lang = documentLanguage;

  await act(async () => {
    hydratedRoot = hydrateRoot(document, element, { onRecoverableError });
  });

  return { reset, onRecoverableError };
}

afterEach(async () => {
  await act(async () => {
    hydratedRoot?.unmount();
  });
  hydratedRoot = undefined;
  document.cookie = `${LOCALE_COOKIE}=;path=/;max-age=0`;
  setBrowserLanguages(["en-US"]);
  resetDocument();
});

describe("resolveEmergencyLocale", () => {
  it("prefers the product locale cookie over browser languages", () => {
    document.cookie = `${LOCALE_COOKIE}=zh-Hans;path=/`;
    setBrowserLanguages(["ja-JP"]);

    expect(resolveEmergencyLocale()).toBe("zh-Hans");
  });

  it("hydrates with the browser locale when no cookie exists", async () => {
    setBrowserLanguages(["ja-JP", "ja"]);
    const { reset, onRecoverableError } = await hydrateGlobalError("ja-JP");

    expect(document.documentElement.lang).toBe("ja-JP");
    expect(document.body).toHaveTextContent("問題が発生しました");
    expect(document.body).not.toHaveTextContent("Something went wrong");
    expect(onRecoverableError).not.toHaveBeenCalled();

    const reload = vi.fn();
    Object.defineProperty(window, "location", {
      configurable: true,
      value: { ...window.location, reload },
    });
    await act(async () => {
      document.querySelector("button")?.click();
    });
    expect(reload).toHaveBeenCalledTimes(1);
    expect(reset).not.toHaveBeenCalled();
  });

  it.each([
    { locale: "zh-Hans", lang: "zh-CN", title: "出现了问题", reload: "重新加载" },
    { locale: "fr", lang: "fr-FR", title: "Une erreur s'est produite", reload: "Recharger" },
  ])("hydrates in $locale from the cookie when the browser uses another language", async ({ locale, lang, title, reload }) => {
    document.cookie = `${LOCALE_COOKIE}=${locale};path=/`;
    setBrowserLanguages(["ja-JP"]);

    const { onRecoverableError } = await hydrateGlobalError("ja-JP");

    expect(document.documentElement.lang).toBe(lang);
    expect(document.body).toHaveTextContent(title);
    expect(document.querySelector("button")).toHaveTextContent(reload);
    expect(document.body).not.toHaveTextContent("Something went wrong");
    expect(document.body).not.toHaveTextContent("問題が発生しました");
    expect(onRecoverableError).not.toHaveBeenCalled();
  });
});

function chunkLoadError() {
  const error = new Error("Loading chunk app/due-date failed.");
  error.name = "ChunkLoadError";
  return error;
}

async function hydrateChunkError() {
  const reset = vi.fn();
  const element = <GlobalError error={chunkLoadError()} reset={reset} />;
  document.open();
  document.write(`<!doctype html>${renderToString(element)}`);
  document.close();
  await act(async () => {
    hydratedRoot = hydrateRoot(document, element);
  });
  return { reset };
}

describe("stale chunk recovery", () => {
  it("reloads automatically once for a chunk error", async () => {
    const reload = vi.fn();
    Object.defineProperty(window, "location", {
      configurable: true,
      value: { ...window.location, reload },
    });
    sessionStorage.clear();
    await hydrateChunkError();
    expect(reload).toHaveBeenCalledTimes(1);
  });

  it("does not reload again within the cooldown", async () => {
    const reload = vi.fn();
    Object.defineProperty(window, "location", {
      configurable: true,
      value: { ...window.location, reload },
    });
    sessionStorage.setItem("multica:chunk-reload-at", String(Date.now()));
    await hydrateChunkError();
    expect(reload).not.toHaveBeenCalled();
  });

  it("reloads the page when the button is clicked", async () => {
    const reload = vi.fn();
    Object.defineProperty(window, "location", {
      configurable: true,
      value: { ...window.location, reload },
    });
    sessionStorage.setItem("multica:chunk-reload-at", String(Date.now()));
    await hydrateChunkError();
    reload.mockClear();
    await act(async () => {
      document.querySelector("button")?.click();
    });
    expect(reload).toHaveBeenCalledTimes(1);
  });

  it("does not automatically reload for a non-chunk error", async () => {
    const reload = vi.fn();
    Object.defineProperty(window, "location", {
      configurable: true,
      value: { ...window.location, reload },
    });
    sessionStorage.clear();
    await hydrateGlobalError("en-US");
    expect(reload).not.toHaveBeenCalled();
  });
});

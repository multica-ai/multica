// @vitest-environment node
import { describe, expect, it } from "vitest";
import { join, resolve, sep } from "node:path";
import { pathToFileURL } from "node:url";
import {
  FILE_REQUEST_FILTER,
  installFileAccessGuard,
  isAllowedFileRequest,
  type FileGuardSession,
} from "./file-access-guard";

// A realistic packaged-app bundle directory and its parent resources dir.
const BUNDLE = resolve(sep, "opt", "Multica.app", "Contents", "Resources", "app");
const RESOURCES = resolve(sep, "opt", "Multica.app", "Contents", "Resources");

/** A file:// URL for a host path, built the way Chromium would request it. */
const fileUrl = (...segments: string[]) => pathToFileURL(join(...segments)).href;

describe("isAllowedFileRequest", () => {
  it("allows the bundle directory itself and files inside it", () => {
    expect(isAllowedFileRequest(pathToFileURL(BUNDLE).href, [BUNDLE])).toBe(true);
    expect(isAllowedFileRequest(fileUrl(BUNDLE, "index.html"), [BUNDLE])).toBe(true);
    expect(isAllowedFileRequest(fileUrl(BUNDLE, "assets", "main.js"), [BUNDLE])).toBe(true);
  });

  it("blocks reads of sensitive files outside every allowed root", () => {
    const token = resolve(sep, "Users", "victim", ".multica", "config.json");
    const storage = resolve(sep, "Users", "victim", "Library", "Application Support", "Multica", "Local Storage");
    expect(isAllowedFileRequest(pathToFileURL(token).href, [BUNDLE])).toBe(false);
    expect(isAllowedFileRequest(fileUrl(storage, "leveldb", "000003.log"), [BUNDLE])).toBe(false);
    expect(isAllowedFileRequest("file:///etc/passwd", [BUNDLE], false)).toBe(false);
  });

  it("blocks a sibling directory that merely shares the root's name prefix", () => {
    expect(isAllowedFileRequest(fileUrl(BUNDLE + "-evil", "secret"), [BUNDLE])).toBe(false);
  });

  it("blocks path traversal out of an allowed root", () => {
    // `app/../config.json` resolves to the Resources dir, which is not allowed
    // when only the bundle is.
    expect(
      isAllowedFileRequest(pathToFileURL(BUNDLE).href + "/../config.json", [BUNDLE]),
    ).toBe(false);
    // Percent-encoded `..` is collapsed by the URL parser before the check.
    expect(
      isAllowedFileRequest(pathToFileURL(BUNDLE).href + "/%2e%2e/config.json", [BUNDLE]),
    ).toBe(false);
  });

  it("blocks non-file URLs and UNC network paths", () => {
    expect(isAllowedFileRequest("https://evil.test/steal", [BUNDLE])).toBe(false);
    expect(isAllowedFileRequest("file://remote-host/share/secret", [BUNDLE])).toBe(false);
    expect(isAllowedFileRequest("not a url", [BUNDLE])).toBe(false);
  });

  it("honors multiple roots and ignores empty ones", () => {
    expect(isAllowedFileRequest(fileUrl(RESOURCES, "app.asar.unpacked", "x"), [BUNDLE, RESOURCES])).toBe(true);
    expect(isAllowedFileRequest(fileUrl(BUNDLE, "x"), ["", BUNDLE])).toBe(true);
    // An empty root must never act as a filesystem-wide allow.
    expect(isAllowedFileRequest(fileUrl(BUNDLE, "x"), [""])).toBe(false);
    expect(isAllowedFileRequest("file:///etc/passwd", [""], false)).toBe(false);
  });

  it("case-folds the root comparison only off Linux", () => {
    const allowed = resolve(sep, "opt", "App", "bundle");
    const recased = pathToFileURL(join(resolve(sep, "opt", "app", "bundle"), "x")).href;
    expect(isAllowedFileRequest(recased, [allowed], false)).toBe(true);
    expect(isAllowedFileRequest(recased, [allowed], true)).toBe(false);
  });
});

describe("installFileAccessGuard", () => {
  function fakeSession() {
    const state: {
      filter?: { urls: string[] };
      listener?: (
        details: { url: string },
        callback: (response: { cancel: boolean }) => void,
      ) => void;
    } = {};
    const session: FileGuardSession = {
      webRequest: {
        onBeforeRequest: (filter, listener) => {
          state.filter = filter;
          state.listener = listener;
        },
      },
    };
    const decide = (url: string): boolean => {
      let response: { cancel: boolean } | undefined;
      state.listener?.({ url }, (value) => {
        response = value;
      });
      if (!response) throw new Error("listener did not answer");
      return response.cancel;
    };
    return { session, state, decide };
  }

  it("registers the file:// filter", () => {
    const { session, state } = fakeSession();
    installFileAccessGuard(session, [BUNDLE]);
    expect(state.filter).toEqual(FILE_REQUEST_FILTER);
  });

  it("permits in-bundle reads and cancels everything else", () => {
    const { session, decide } = fakeSession();
    installFileAccessGuard(session, [BUNDLE]);
    expect(decide(fileUrl(BUNDLE, "index.html"))).toBe(false);
    expect(decide("file:///etc/passwd")).toBe(true);
    expect(decide("file://remote-host/share/secret")).toBe(true);
  });

  it("drops empty roots before matching", () => {
    const { session, decide } = fakeSession();
    installFileAccessGuard(session, ["", BUNDLE]);
    expect(decide(fileUrl(BUNDLE, "index.html"))).toBe(false);
    expect(decide("file:///etc/passwd")).toBe(true);
  });
});

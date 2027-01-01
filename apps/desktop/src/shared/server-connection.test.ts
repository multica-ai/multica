// @vitest-environment node
import { describe, expect, it } from "vitest";
import { parseServerAddress, resolveServerAppUrl } from "./server-connection";

describe("parseServerAddress", () => {
  it.each([
    ["localhost:8080", "http://localhost:8080"],
    ["127.0.0.1:8080", "http://127.0.0.1:8080"],
    ["[::1]:8080", "http://[::1]:8080"],
    ["192.168.1.20:8080", "http://192.168.1.20:8080"],
    ["172.20.0.4", "http://172.20.0.4"],
    ["nas:8080", "http://nas:8080"],
    ["multica.local", "http://multica.local"],
    ["api.example.com", "https://api.example.com"],
    ["172.40.0.4", "https://172.40.0.4"],
    ["http://api.example.com", "http://api.example.com"],
    ["  https://example.com/multica/?a=1#b  ", "https://example.com/multica"],
  ])("reads %s as %s", (input, expected) => {
    expect(parseServerAddress(input)).toBe(expected);
  });

  it.each(["", "   ", "not a url", "ftp://example.com", "https://me:pw@example.com", "javascript:alert(1)"])(
    "refuses %j",
    (input) => {
      expect(parseServerAddress(input)).toBeNull();
    },
  );
});

describe("resolveServerAppUrl", () => {
  it("trusts the address a local server announces to its own machine", () => {
    expect(
      resolveServerAppUrl("http://localhost:8080", "http://localhost:3000"),
    ).toEqual({ appUrl: "http://localhost:3000", appUrlCertain: true });
  });

  it("moves an announced localhost to the host that was reached, as a guess", () => {
    expect(
      resolveServerAppUrl("http://192.168.1.20:8080", "http://localhost:3000"),
    ).toEqual({ appUrl: "http://192.168.1.20:3000", appUrlCertain: false });
  });

  it.each([undefined, "", 42, "ftp://example.com"])(
    "derives a guess when the server announces %j",
    (announced) => {
      expect(resolveServerAppUrl("https://api.example.com", announced)).toEqual({
        appUrl: "https://example.com",
        appUrlCertain: false,
      });
    },
  );
});

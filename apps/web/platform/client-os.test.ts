// @vitest-environment node
import { describe, expect, it } from "vitest";
import { detectWebOS } from "./client-os";

describe("detectWebOS", () => {
  it.each([
    ["MacIntel", "Mozilla/5.0", 0, "macos"],
    ["MacIntel", "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7)", undefined, "macos"],
    ["MacIntel", "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7)", 5, "ios"],
    ["Win32", "Mozilla/5.0", 0, "windows"],
    ["Linux x86_64", "Mozilla/5.0 (X11; Linux x86_64)", 0, "linux"],
    ["Linux armv8l", "Mozilla/5.0 (Linux; Android 15)", 5, "android"],
    ["Linux x86_64", "Mozilla/5.0 (X11; CrOS x86_64)", 0, "chromeos"],
    ["MacIntel", "Mozilla/5.0 (iPhone; CPU iPhone OS 18_0)", 5, "ios"],
  ])("maps %s (touch=%s) to %s", (platform, userAgent, maxTouchPoints, expected) => {
    expect(
      detectWebOS({ platform, userAgent, maxTouchPoints } as Navigator),
    ).toBe(expected);
  });
});

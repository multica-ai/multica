// @vitest-environment node
import { describe, expect, it } from "vitest";
import { parseWithFallback } from "./schema";
import { AppConfigSchema, GoogleDriveAuthorizationSchema, GoogleDriveSharingSchema, GoogleDriveStatusSchema } from "./schemas";

describe("Google Drive wire schemas", () => {
  it("leaves the integration hidden with an older or malformed server config", () => {
    expect(AppConfigSchema.parse({}).google_drive_available).toBeUndefined();
    expect(AppConfigSchema.parse({ google_drive_available: "true" }).google_drive_available).toBe(false);
    expect(AppConfigSchema.parse({ google_drive_available: true }).google_drive_available).toBe(true);
  });

  it("falls back to disconnected when status flags have unexpected types", () => {
    const fallback = { available: false, connected: false };
    expect(parseWithFallback({ available: true, connected: "yes" }, GoogleDriveStatusSchema, fallback, {
      endpoint: "/google-drive",
    })).toEqual(fallback);
    expect(GoogleDriveAuthorizationSchema.safeParse({ authorization_url: 42 }).success).toBe(false);
  });

  it("accepts older statuses and validates authorized emails and sharing counts", () => {
    const status = { available: true, connected: true };
    expect(GoogleDriveStatusSchema.parse(status)).toEqual(status);
    expect(GoogleDriveStatusSchema.parse({ ...status, account_email: "owner@example.test" }).account_email).toBe("owner@example.test");
    expect(GoogleDriveStatusSchema.safeParse({ ...status, account_email: 42 }).success).toBe(false);
    expect(GoogleDriveSharingSchema.safeParse({ granted: 2, unchanged: 1, failed: ["blocked@example.test"] }).success).toBe(true);
    expect(GoogleDriveSharingSchema.safeParse({ granted: -1, unchanged: 0, failed: [] }).success).toBe(false);
  });
});

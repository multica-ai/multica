// @vitest-environment node
import { describe, expect, it } from "vitest";

import { StorageCleanupPreviewSchema, StorageCleanupResultSchema } from "../api/schemas";

describe("StorageCleanupPreviewSchema", () => {
  it("reads a preview with its cutoff", () => {
    expect(
      StorageCleanupPreviewSchema.parse({
        created_before: "2026-09-22T08:00:00.123456Z",
        as_of: "2026-12-21T08:00:00.123456Z",
        attachment_count: 12,
        issue_count: 4,
        total_bytes: 4_200_000_000,
      }),
    ).toEqual({
      createdBefore: "2026-09-22T08:00:00.123456Z",
      asOf: "2026-12-21T08:00:00.123456Z",
      attachmentCount: 12,
      issueCount: 4,
      totalBytes: 4_200_000_000,
    });
  });

  it("reads a malformed preview as one without a cutoff, which cannot be run", () => {
    expect(StorageCleanupPreviewSchema.parse({ created_before: 5, as_of: 1, attachment_count: "12", total_bytes: -1 })).toEqual({
      createdBefore: "",
      asOf: "",
      attachmentCount: 0,
      issueCount: 0,
      totalBytes: 0,
    });
    expect(StorageCleanupPreviewSchema.parse({})).toEqual({
      createdBefore: "",
      asOf: "",
      attachmentCount: 0,
      issueCount: 0,
      totalBytes: 0,
    });
  });
});

describe("StorageCleanupResultSchema", () => {
  it("reads a cleanup that has more to do", () => {
    expect(StorageCleanupResultSchema.parse({ deleted_count: 500, freed_bytes: 9_000, has_more: true })).toEqual({
      deletedCount: 500,
      freedBytes: 9_000,
      hasMore: true,
      remainingCount: 0,
    });
  });

  it("reads what a finished cleanup left behind", () => {
    expect(StorageCleanupResultSchema.parse({ deleted_count: 3, freed_bytes: 900, has_more: false, remaining_count: 1 })).toEqual({
      deletedCount: 3,
      freedBytes: 900,
      hasMore: false,
      remainingCount: 1,
    });
  });

  it("reads a malformed result as finished, so the client never loops on it", () => {
    expect(StorageCleanupResultSchema.parse({ deleted_count: "5", has_more: "yes" })).toEqual({
      deletedCount: 0,
      freedBytes: 0,
      hasMore: false,
      remainingCount: 0,
    });
  });
});

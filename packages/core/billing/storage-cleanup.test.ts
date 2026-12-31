// @vitest-environment node
import { describe, expect, it } from "vitest";

import { StorageCleanupPreviewSchema, StorageCleanupResultSchema } from "../api/schemas";

describe("StorageCleanupPreviewSchema", () => {
  it("reads a pinned preview with one entry per age", () => {
    expect(
      StorageCleanupPreviewSchema.parse({
        preview_id: "0193-preview",
        options: [
          { older_than_days: 30, attachment_count: 12, issue_count: 4, unused_count: 2, total_bytes: 4_200_000_000 },
          { older_than_days: 90, attachment_count: 0, issue_count: 0, total_bytes: 0 },
        ],
        unused_check_failed: true,
      }),
    ).toEqual({
      previewId: "0193-preview",
      options: [
        { olderThanDays: 30, attachmentCount: 12, issueCount: 4, unusedCount: 2, totalBytes: 4_200_000_000 },
        { olderThanDays: 90, attachmentCount: 0, issueCount: 0, unusedCount: 0, totalBytes: 0 },
      ],
      unusedCheckFailed: true,
    });
  });

  it("reads a malformed preview as one without an ID, which cannot be run", () => {
    expect(StorageCleanupPreviewSchema.parse({ preview_id: 5, options: "all", unused_check_failed: "yes" })).toEqual({
      previewId: "",
      options: [],
      unusedCheckFailed: false,
    });
    expect(StorageCleanupPreviewSchema.parse({})).toEqual({ previewId: "", options: [], unusedCheckFailed: false });
    expect(
      StorageCleanupPreviewSchema.parse({
        preview_id: "p",
        options: [{ older_than_days: "30", attachment_count: -1 }],
      }),
    ).toEqual({
      previewId: "p",
      options: [{ olderThanDays: 0, attachmentCount: 0, issueCount: 0, unusedCount: 0, totalBytes: 0 }],
      unusedCheckFailed: false,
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

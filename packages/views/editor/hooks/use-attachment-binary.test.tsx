// @vitest-environment jsdom
import { beforeEach, describe, expect, it, vi } from "vitest";
import { renderHook, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import type { ReactNode } from "react";

const { getAttachmentBinaryContentMock, routeSlugState } = vi.hoisted(() => ({
  getAttachmentBinaryContentMock: vi.fn(),
  routeSlugState: { current: "ws-slug-a" as string | null },
}));

vi.mock("@multica/core/api", () => ({
  api: {
    getAttachmentBinaryContent: getAttachmentBinaryContentMock,
  },
}));

vi.mock("@multica/core/paths", () => ({
  useWorkspaceSlug: () => routeSlugState.current,
}));

import { useAttachmentBinary } from "./use-attachment-binary";

describe("useAttachmentBinary workspace cache isolation", () => {
  beforeEach(() => {
    getAttachmentBinaryContentMock.mockReset();
    routeSlugState.current = "ws-slug-a";
  });

  it("refetches when workspaceId changes for the same attachmentId", async () => {
    const bufA = new Uint8Array([1, 2, 3]).buffer;
    const bufB = new Uint8Array([4, 5, 6]).buffer;
    getAttachmentBinaryContentMock
      .mockResolvedValueOnce({ data: bufA, originalContentType: "application/zip" })
      .mockResolvedValueOnce({ data: bufB, originalContentType: "application/zip" });

    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    const wrapper = ({ children }: { children: ReactNode }) => (
      <QueryClientProvider client={qc}>{children}</QueryClientProvider>
    );

    const { result, rerender } = renderHook(
      ({ ws }: { ws: string }) => useAttachmentBinary("att-shared", ws),
      { initialProps: { ws: "ws-1" }, wrapper },
    );

    await waitFor(() => expect(result.current.data?.data).toBe(bufA));
    expect(getAttachmentBinaryContentMock).toHaveBeenCalledTimes(1);
    expect(getAttachmentBinaryContentMock).toHaveBeenLastCalledWith("att-shared", {
      workspaceId: "ws-1",
    });

    // Switching workspace for the same attachmentId must NOT reuse ws-1's cache.
    rerender({ ws: "ws-2" });
    await waitFor(() => expect(result.current.data?.data).toBe(bufB));
    expect(getAttachmentBinaryContentMock).toHaveBeenCalledTimes(2);
    expect(getAttachmentBinaryContentMock).toHaveBeenLastCalledWith("att-shared", {
      workspaceId: "ws-2",
    });
  });

  it("refetches when active route workspace slug changes without an explicit workspaceId", async () => {
    const bufA = new Uint8Array([7]).buffer;
    const bufB = new Uint8Array([8]).buffer;
    getAttachmentBinaryContentMock
      .mockResolvedValueOnce({ data: bufA, originalContentType: "application/zip" })
      .mockResolvedValueOnce({ data: bufB, originalContentType: "application/zip" });

    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    const wrapper = ({ children }: { children: ReactNode }) => (
      <QueryClientProvider client={qc}>{children}</QueryClientProvider>
    );

    const { result, rerender } = renderHook(
      () => useAttachmentBinary("att-same", null),
      { wrapper },
    );

    await waitFor(() => expect(result.current.data?.data).toBe(bufA));
    expect(getAttachmentBinaryContentMock).toHaveBeenCalledTimes(1);

    routeSlugState.current = "ws-slug-b";
    rerender();
    await waitFor(() => expect(result.current.data?.data).toBe(bufB));
    expect(getAttachmentBinaryContentMock).toHaveBeenCalledTimes(2);
  });
});

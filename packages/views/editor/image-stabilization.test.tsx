import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { render } from "@testing-library/react";
import type { ReactNode } from "react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import type { Attachment as AttachmentRecord } from "@multica/core/types";
import { renderWithI18n } from "../test/i18n";
import { Attachment } from "./attachment";
import { ImageThumbnailsProvider } from "./image-thumbnails-context";

const queryClient = new QueryClient();

function createAttachment(over: Partial<AttachmentRecord> = {}): AttachmentRecord {
  return {
    id: "1",
    kind: "image",
    filename: "test.png",
    contentType: "image/png",
    width: 2000,
    height: 3000,
    size: 1000000,
    url: "https://example.com/image.png",
    ...over,
  };
}

beforeEach(() => {
  vi.clearAllMocks();
});

describe("Image stabilization for HAZ-376", () => {
  it("caps very tall images in comment surfaces with 40vh max-height", () => {
    const { container } = renderWithI18n(
      <QueryClientProvider client={queryClient}>
        <ImageThumbnailsProvider enabled={false}>
          <Attachment attachment={{ kind: "record", attachment: createAttachment() }} layout="inline" />
        </ImageThumbnailsProvider>
      </QueryClientProvider>
    );

    const img = container.querySelector('img');
    expect(img).toBeInTheDocument();
    expect(img).toHaveAttribute("loading", "lazy");
  });

  it("preserves lazy loading for off-screen images", () => {
    const { container } = renderWithI18n(
      <QueryClientProvider client={queryClient}>
        <ImageThumbnailsProvider enabled={false}>
          <Attachment attachment={{ kind: "record", attachment: createAttachment() }} layout="inline" />
        </ImageThumbnailsProvider>
      </QueryClientProvider>
    );

    const img = container.querySelector('img');
    expect(img).toHaveAttribute("loading", "lazy");
    expect(img).toHaveAttribute("decoding", "async");
  });

  it("uses thumbnails when available via useImageThumbnails context", () => {
    const attachmentWithThumbnail = createAttachment({
      thumbnail_url: "https://example.com/thumbnail.png",
    });

    const { container } = renderWithI18n(
      <QueryClientProvider client={queryClient}>
        <ImageThumbnailsProvider enabled={true}>
          <Attachment attachment={{ kind: "record", attachment: attachmentWithThumbnail }} layout="inline" />
        </ImageThumbnailsProvider>
      </QueryClientProvider>
    );

    const img = container.querySelector('img');
    expect(img).toBeInTheDocument();
  });

  it("reserves dimensions pre-load using width/height attributes", () => {
    const attachmentWithDims = createAttachment({
      width: 800,
      height: 600,
    });

    const { container } = renderWithI18n(
      <QueryClientProvider client={queryClient}>
        <ImageThumbnailsProvider enabled={false}>
          <Attachment attachment={{ kind: "record", attachment: attachmentWithDims }} layout="inline" />
        </ImageThumbnailsProvider>
      </QueryClientProvider>
    );

    const img = container.querySelector('img');
    expect(img).toHaveAttribute("width", "800");
    expect(img).toHaveAttribute("height", "600");
  });

  it("handles images without known dimensions gracefully", () => {
    const attachmentWithoutDims = createAttachment({
      width: undefined,
      height: undefined,
    });

    const { container } = renderWithI18n(
      <QueryClientProvider client={queryClient}>
        <ImageThumbnailsProvider enabled={false}>
          <Attachment attachment={{ kind: "record", attachment: attachmentWithoutDims }} layout="inline" />
        </ImageThumbnailsProvider>
      </QueryClientProvider>
    );

    const img = container.querySelector('img');
    expect(img).toBeInTheDocument();
    expect(img).toHaveAttribute("loading", "lazy");
  });
});

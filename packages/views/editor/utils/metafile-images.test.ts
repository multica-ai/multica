// @vitest-environment jsdom
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { convertMetafileImages } from "./metafile-images";
import type {
  MetafileWorkerLike,
  MetafileWorkerRequest,
  MetafileWorkerResponse,
} from "./metafile";
import {
  METAFILE_MAX_ENTRY_BYTES,
  METAFILE_MAX_TOTAL_BYTES,
} from "./metafile";

function buildEmf(): Uint8Array {
  const bytes = new Uint8Array(88 + 24 + 20);
  const view = new DataView(bytes.buffer);
  view.setUint32(0, 1, true);
  view.setUint32(4, 88, true);
  view.setInt32(16, 100, true);
  view.setInt32(20, 50, true);
  view.setInt32(32, 2646, true);
  view.setInt32(36, 1323, true);
  view.setUint32(40, 0x464d4520, true);
  view.setUint32(44, 0x00010000, true);
  view.setUint32(48, bytes.byteLength, true);
  view.setUint32(52, 3, true);
  view.setUint16(56, 1, true);
  view.setInt32(72, 100, true);
  view.setInt32(76, 50, true);
  view.setInt32(80, 2646, true);
  view.setInt32(84, 1323, true);
  view.setUint32(88, 43, true);
  view.setUint32(92, 24, true);
  view.setInt32(104, 100, true);
  view.setInt32(108, 50, true);
  view.setUint32(112, 14, true);
  view.setUint32(116, 20, true);
  view.setUint32(128, 20, true);
  return bytes;
}

function buildWmf(): Uint8Array {
  const bytes = new Uint8Array(24);
  const view = new DataView(bytes.buffer);
  view.setUint16(0, 1, true);
  view.setUint16(2, 9, true);
  view.setUint16(4, 0x0300, true);
  return bytes;
}

function dataUrl(bytes: Uint8Array, mime = "image/x-emf"): string {
  return `data:${mime};base64,${Buffer.from(bytes).toString("base64")}`;
}

class FakeWorker implements MetafileWorkerLike {
  requests: MetafileWorkerRequest[] = [];
  terminated = false;
  private messageListeners: ((event: MessageEvent<MetafileWorkerResponse>) => void)[] = [];
  private errorListeners: ((event: Event) => void)[] = [];
  private readonly handler: (request: MetafileWorkerRequest, worker: FakeWorker) => void;

  constructor(handler: (request: MetafileWorkerRequest, worker: FakeWorker) => void) {
    this.handler = handler;
  }

  postMessage(message: MetafileWorkerRequest): void {
    this.requests.push(message);
    this.handler(message, this);
  }

  addEventListener(
    type: "message" | "error",
    listener: ((event: MessageEvent<MetafileWorkerResponse>) => void) | ((event: Event) => void),
  ): void {
    if (type === "message") {
      this.messageListeners.push(listener as (event: MessageEvent<MetafileWorkerResponse>) => void);
    } else {
      this.errorListeners.push(listener as (event: Event) => void);
    }
  }

  terminate(): void {
    this.terminated = true;
  }

  respond(response: MetafileWorkerResponse): void {
    if (this.terminated) return;
    for (const listener of this.messageListeners) {
      listener({ data: response } as MessageEvent<MetafileWorkerResponse>);
    }
  }

  fail(): void {
    for (const listener of this.errorListeners) listener(new Event("error"));
  }
}

function imageBody(sources: string[]): HTMLElement {
  const body = document.createElement("div");
  for (const src of sources) {
    const image = document.createElement("img");
    image.setAttribute("src", src);
    body.append(image);
  }
  return body;
}

const original = dataUrl(buildEmf());
const converted = "data:image/svg+xml;base64,PHN2Zy8+";
const png = "data:image/png;base64,iVBORw0KGgo=";

describe("convertMetafileImages", () => {
  beforeEach(() => {
    vi.useFakeTimers();
  });

  afterEach(() => {
    vi.useRealTimers();
    vi.restoreAllMocks();
  });

  it("converts a repeated image once and updates every use", async () => {
    const body = imageBody([original, png, original]);
    const workers: FakeWorker[] = [];
    const promise = convertMetafileImages(body, new AbortController().signal, {
      createWorker: () => {
        const worker = new FakeWorker((request) => {
          worker.respond({ id: request.id, ok: true, svg: converted, inflatedBytes: request.bytes.byteLength });
        });
        workers.push(worker);
        return worker;
      },
    });
    await vi.runAllTimersAsync();
    await promise;

    expect(workers).toHaveLength(1);
    expect(workers[0]!.requests).toHaveLength(1);
    const images = [...body.querySelectorAll("img")];
    expect(images.map((image) => image.getAttribute("src"))).toEqual([converted, png, converted]);
    expect(workers[0]!.terminated).toBe(true);
  });

  it("keeps original images on a per-image timeout", async () => {
    const body = imageBody([original]);
    const workers: FakeWorker[] = [];
    const promise = convertMetafileImages(body, new AbortController().signal, {
      createWorker: () => {
        const worker = new FakeWorker(() => undefined);
        workers.push(worker);
        return worker;
      },
      perImageTimeoutMs: 5_000,
      totalTimeoutMs: 20_000,
    });
    await vi.advanceTimersByTimeAsync(5_000);
    await promise;

    expect(workers[0]!.terminated).toBe(true);
    expect(body.querySelector("img")!.getAttribute("src")).toBe(original);
  });

  it("bounds several slow images with the whole-document timeout", async () => {
    const second = dataUrl(new Uint8Array([...buildEmf(), 0]), "image/x-wmf");
    const body = imageBody([original, second]);
    const workers: FakeWorker[] = [];
    const promise = convertMetafileImages(body, new AbortController().signal, {
      createWorker: () => {
        const worker = new FakeWorker((request) => {
          if (request.id === 1) {
            setTimeout(() => {
              worker.respond({ id: request.id, ok: true, svg: converted, inflatedBytes: request.bytes.byteLength });
            }, 800);
          }
        });
        workers.push(worker);
        return worker;
      },
      perImageTimeoutMs: 5_000,
      totalTimeoutMs: 1_500,
    });
    await vi.advanceTimersByTimeAsync(1_500);
    await promise;

    expect(workers[0]!.requests).toHaveLength(2);
    expect(workers[0]!.terminated).toBe(true);
    const images = [...body.querySelectorAll("img")];
    expect(images.map((image) => image.getAttribute("src"))).toEqual([converted, second]);
  });

  it("terminates the worker when the preview closes", async () => {
    const body = imageBody([original]);
    const controller = new AbortController();
    const workers: FakeWorker[] = [];
    const promise = convertMetafileImages(body, controller.signal, {
      createWorker: () => {
        const worker = new FakeWorker(() => undefined);
        workers.push(worker);
        return worker;
      },
    });
    await vi.advanceTimersByTimeAsync(0);
    expect(workers[0]!.requests).toHaveLength(1);
    controller.abort();
    await promise;

    expect(workers[0]!.terminated).toBe(true);
    expect(body.querySelector("img")!.getAttribute("src")).toBe(original);
  });

  it("terminates the worker and keeps originals when the worker errors", async () => {
    const body = imageBody([original]);
    const workers: FakeWorker[] = [];
    const promise = convertMetafileImages(body, new AbortController().signal, {
      createWorker: () => {
        const worker = new FakeWorker((_, current) => current.fail());
        workers.push(worker);
        return worker;
      },
    });
    await vi.advanceTimersByTimeAsync(0);
    await promise;

    expect(workers[0]!.terminated).toBe(true);
    expect(body.querySelector("img")!.getAttribute("src")).toBe(original);
  });

  it("enforces the 32 MiB per-image and 64 MiB total limits", async () => {
    const second = dataUrl(new Uint8Array([...buildEmf(), 1]), "image/x-wmf");
    const third = dataUrl(new Uint8Array([...buildEmf(), 2]), "image/x-wmf");
    const body = imageBody([original, second, third]);
    const workers: FakeWorker[] = [];
    const promise = convertMetafileImages(body, new AbortController().signal, {
      createWorker: () => {
        const worker = new FakeWorker((request) => {
          // Pretend every request expands to the full entry limit.
          worker.respond({
            id: request.id,
            ok: true,
            svg: converted,
            inflatedBytes: METAFILE_MAX_ENTRY_BYTES,
          });
        });
        workers.push(worker);
        return worker;
      },
    });
    await vi.advanceTimersByTimeAsync(0);
    await promise;

    expect(METAFILE_MAX_TOTAL_BYTES).toBe(2 * METAFILE_MAX_ENTRY_BYTES);
    // Two full entries exhaust the total budget; the third image is not sent.
    expect(workers[0]!.requests).toHaveLength(2);
    expect(workers[0]!.requests[0]!.maxBytes).toBe(METAFILE_MAX_ENTRY_BYTES);
    expect(workers[0]!.requests[1]!.maxBytes).toBe(METAFILE_MAX_ENTRY_BYTES);
    const images = [...body.querySelectorAll("img")];
    expect(images.map((image) => image.getAttribute("src"))).toEqual([converted, converted, third]);
  });

  it("stops when the total inflated budget is exhausted across distinct images", async () => {
    const second = dataUrl(new Uint8Array([...buildEmf(), 1]), "image/x-wmf");
    const third = dataUrl(new Uint8Array([...buildEmf(), 2]), "image/x-wmf");
    const body = imageBody([original, second, third]);
    const workers: FakeWorker[] = [];
    const promise = convertMetafileImages(body, new AbortController().signal, {
      createWorker: () => {
        const worker = new FakeWorker((request) => {
          worker.respond({
            id: request.id,
            ok: true,
            svg: converted,
            inflatedBytes: 200,
          });
        });
        workers.push(worker);
        return worker;
      },
      maxEntryBytes: 1000,
      maxTotalBytes: 400,
    });
    await vi.advanceTimersByTimeAsync(0);
    await promise;

    // 200 + 200 exhausts the 400 byte total; the third image is never sent.
    expect(workers[0]!.requests).toHaveLength(2);
    expect(workers[0]!.requests[0]!.maxBytes).toBe(400);
    expect(workers[0]!.requests[1]!.maxBytes).toBe(200);
    const images = [...body.querySelectorAll("img")];
    expect(images.map((image) => image.getAttribute("src"))).toEqual([converted, converted, third]);
  });

  it("counts failed conversions toward the total budget", async () => {
    const second = dataUrl(new Uint8Array([...buildEmf(), 1]), "image/x-wmf");
    const third = dataUrl(new Uint8Array([...buildEmf(), 2]), "image/x-wmf");
    const body = imageBody([original, second, third]);
    const workers: FakeWorker[] = [];
    const promise = convertMetafileImages(body, new AbortController().signal, {
      createWorker: () => {
        const worker = new FakeWorker((request) => {
          worker.respond({
            id: request.id,
            ok: true,
            svg: null,
            inflatedBytes: 200,
          });
        });
        workers.push(worker);
        return worker;
      },
      maxEntryBytes: 1000,
      maxTotalBytes: 400,
    });
    await vi.advanceTimersByTimeAsync(0);
    await promise;

    expect(workers[0]!.requests).toHaveLength(2);
    const images = [...body.querySelectorAll("img")];
    expect(images.map((image) => image.getAttribute("src"))).toEqual([original, second, third]);
  });

  it("stops when a failed conversion does not report its inflated size", async () => {
    const second = dataUrl(new Uint8Array([...buildEmf(), 1]), "image/x-wmf");
    const body = imageBody([original, second]);
    const workers: FakeWorker[] = [];
    const promise = convertMetafileImages(body, new AbortController().signal, {
      createWorker: () => {
        const worker = new FakeWorker((request) => {
          worker.respond({ id: request.id, ok: false, reason: "error" });
        });
        workers.push(worker);
        return worker;
      },
    });
    await vi.advanceTimersByTimeAsync(0);
    await promise;

    expect(workers[0]!.requests).toHaveLength(1);
    const images = [...body.querySelectorAll("img")];
    expect(images.map((image) => image.getAttribute("src"))).toEqual([original, second]);
  });

  it("skips an oversized image and still converts smaller images after it", async () => {
    const wmf = buildWmf();
    const body = imageBody([original, dataUrl(wmf, "image/x-wmf")]);
    const workers: FakeWorker[] = [];
    const promise = convertMetafileImages(body, new AbortController().signal, {
      createWorker: () => {
        const worker = new FakeWorker((request) => {
          worker.respond({ id: request.id, ok: true, svg: converted, inflatedBytes: request.bytes.byteLength });
        });
        workers.push(worker);
        return worker;
      },
      maxEntryBytes: 100,
    });
    await vi.advanceTimersByTimeAsync(0);
    await promise;

    // The 132-byte EMF exceeds the 100-byte entry limit and is skipped; the
    // 24-byte WMF after it is still converted.
    expect(workers[0]!.requests).toHaveLength(1);
    expect(workers[0]!.requests[0]!.bytes).toEqual(wmf);
    const images = [...body.querySelectorAll("img")];
    expect(images.map((image) => image.getAttribute("src"))).toEqual([original, converted]);
  });

  it("stops on a worker budget rejection", async () => {
    const second = dataUrl(new Uint8Array([...buildEmf(), 1]), "image/x-wmf");
    const body = imageBody([original, second]);
    const workers: FakeWorker[] = [];
    const promise = convertMetafileImages(body, new AbortController().signal, {
      createWorker: () => {
        const worker = new FakeWorker((request) => {
          worker.respond({ id: request.id, ok: false, reason: "budget" });
        });
        workers.push(worker);
        return worker;
      },
    });
    await vi.advanceTimersByTimeAsync(0);
    await promise;

    expect(workers[0]!.requests).toHaveLength(1);
    const images = [...body.querySelectorAll("img")];
    expect(images.map((image) => image.getAttribute("src"))).toEqual([original, second]);
  });
});

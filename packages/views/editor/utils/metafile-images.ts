import {
  base64DecodedLength,
  decodeBase64Bytes,
  isMetafileDataUrl,
  METAFILE_MAX_ENTRY_BYTES,
  METAFILE_MAX_TOTAL_BYTES,
  METAFILE_PER_IMAGE_TIMEOUT_MS,
  METAFILE_TOTAL_TIMEOUT_MS,
  parseBase64DataUrl,
  type MetafileWorkerLike,
  type MetafileWorkerResponse,
} from "./metafile";

const SVG_NAMESPACE = "http://www.w3.org/2000/svg";

export interface MetafileConversionOptions {
  createWorker?: () => MetafileWorkerLike | null;
  perImageTimeoutMs?: number;
  totalTimeoutMs?: number;
  maxEntryBytes?: number;
  maxTotalBytes?: number;
}

interface ImageTarget {
  element: Element;
  attribute: string;
}

interface MetafileTarget {
  src: string;
  payload: string;
  targets: ImageTarget[];
}

function defaultCreateWorker(): MetafileWorkerLike | null {
  if (typeof Worker === "undefined") return null;
  try {
    return new Worker(new URL("./metafile-worker.ts", import.meta.url), {
      type: "module",
      name: "multica-docx-metafile",
    }) as unknown as MetafileWorkerLike;
  } catch {
    return null;
  }
}

function collectTargets(body: HTMLElement): MetafileTarget[] {
  const bySrc = new Map<string, MetafileTarget>();
  for (const element of body.querySelectorAll("img, image")) {
    const attribute = element.namespaceURI === SVG_NAMESPACE ? "href" : "src";
    const src =
      element.getAttribute(attribute) ??
      (attribute === "href" ? element.getAttribute("xlink:href") : null);
    if (!src?.startsWith("data:")) continue;
    const existing = bySrc.get(src);
    if (existing) {
      existing.targets.push({ element, attribute });
      continue;
    }
    if (!isMetafileDataUrl(src)) continue;
    const parsed = parseBase64DataUrl(src);
    if (!parsed) continue;
    bySrc.set(src, {
      src,
      payload: parsed.payload,
      targets: [{ element, attribute }],
    });
  }
  return [...bySrc.values()];
}

async function convertTargets(
  targets: MetafileTarget[],
  signal: AbortSignal,
  options: MetafileConversionOptions,
): Promise<Map<string, string>> {
  const results = new Map<string, string>();
  if (signal.aborted || targets.length === 0) return results;
  const createWorker = options.createWorker ?? defaultCreateWorker;
  const worker = createWorker();
  if (!worker) return results;

  const perImageTimeoutMs = options.perImageTimeoutMs ?? METAFILE_PER_IMAGE_TIMEOUT_MS;
  const totalTimeoutMs = options.totalTimeoutMs ?? METAFILE_TOTAL_TIMEOUT_MS;
  const maxEntryBytes = options.maxEntryBytes ?? METAFILE_MAX_ENTRY_BYTES;
  const maxTotalBytes = options.maxTotalBytes ?? METAFILE_MAX_TOTAL_BYTES;

  let terminated = false;
  let pending: { id: number; settle: (response: MetafileWorkerResponse | null) => void } | null = null;
  const terminate = () => {
    if (terminated) return;
    terminated = true;
    worker.terminate();
    pending?.settle(null);
  };
  const onAbort = () => terminate();
  signal.addEventListener("abort", onAbort, { once: true });
  const totalTimer = setTimeout(terminate, totalTimeoutMs);
  worker.addEventListener("message", (event) => {
    if (event.data?.id === pending?.id) pending.settle(event.data);
  });
  worker.addEventListener("error", () => terminate());

  let nextId = 1;
  let remaining = maxTotalBytes;
  try {
    for (const target of targets) {
      if (terminated || signal.aborted || remaining <= 0) break;
      const limit = Math.min(maxEntryBytes, remaining);
      if (base64DecodedLength(target.payload) > limit) continue;
      const bytes = decodeBase64Bytes(target.payload);
      if (!bytes) continue;
      if (signal.aborted || terminated) break;
      const id = nextId++;
      const response = await new Promise<MetafileWorkerResponse | null>((resolve) => {
        let settled = false;
        const settle = (value: MetafileWorkerResponse | null) => {
          if (settled) return;
          settled = true;
          clearTimeout(timer);
          if (pending?.id === id) pending = null;
          resolve(value);
        };
        const timer = setTimeout(() => {
          terminate();
          settle(null);
        }, perImageTimeoutMs);
        pending = { id, settle };
        try {
          worker.postMessage({ id, bytes, maxBytes: limit }, [bytes.buffer]);
        } catch {
          terminate();
          settle(null);
        }
      });
      if (!response) break;
      if (!response.ok) {
        if (response.reason === "budget" || response.inflatedBytes === undefined) break;
        remaining = Math.max(0, remaining - response.inflatedBytes);
        continue;
      }
      remaining = Math.max(0, remaining - response.inflatedBytes);
      if (response.svg) results.set(target.src, response.svg);
    }
  } finally {
    clearTimeout(totalTimer);
    signal.removeEventListener("abort", onAbort);
    terminate();
  }
  return results;
}

/**
 * Word and WPS store diagrams, equations and legacy pictures as Windows
 * metafiles (EMF/WMF), which browsers cannot decode. Convert them to SVG in a
 * terminable worker; other images and failed conversions stay untouched.
 */
export async function convertMetafileImages(
  body: HTMLElement,
  signal: AbortSignal,
  options: MetafileConversionOptions = {},
): Promise<void> {
  const targets = collectTargets(body);
  if (targets.length === 0 || signal.aborted) return;
  const results = await convertTargets(targets, signal, options);
  if (signal.aborted) return;
  for (const target of targets) {
    const converted = results.get(target.src);
    if (!converted) continue;
    for (const { element, attribute } of target.targets) {
      element.setAttribute(attribute, converted);
    }
  }
}

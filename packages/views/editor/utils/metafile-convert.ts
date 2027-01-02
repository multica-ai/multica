import { convertMetafileToSvgDataUrl } from "emf-converter";
import { inflateMetafileBytes, isRawMetafileHeader, METAFILE_MAX_ENTRY_BYTES } from "./metafile";

export async function convertMetafileBytes(
  bytes: Uint8Array,
  maxBytes = METAFILE_MAX_ENTRY_BYTES,
): Promise<{ svg: string | null; inflatedBytes: number }> {
  const inflated = await inflateMetafileBytes(bytes, maxBytes);
  // Only a raw EMF/WMF is passed to the converter; a second gzip layer would
  // otherwise be inflated again inside emf-converter under its own 256 MiB limit.
  if (!isRawMetafileHeader(inflated.bytes)) {
    return { svg: null, inflatedBytes: inflated.inflatedBytes };
  }
  try {
    const svg = await convertMetafileToSvgDataUrl(inflated.bytes);
    return { svg, inflatedBytes: inflated.inflatedBytes };
  } catch {
    return { svg: null, inflatedBytes: inflated.inflatedBytes };
  }
}

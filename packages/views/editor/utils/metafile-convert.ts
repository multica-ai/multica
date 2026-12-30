import { convertMetafileToSvgDataUrl } from "emf-converter";
import { inflateMetafileBytes, METAFILE_MAX_ENTRY_BYTES } from "./metafile";

export async function convertMetafileBytes(
  bytes: Uint8Array,
  maxBytes = METAFILE_MAX_ENTRY_BYTES,
): Promise<{ svg: string | null; inflatedBytes: number }> {
  const inflated = await inflateMetafileBytes(bytes, maxBytes);
  const svg = await convertMetafileToSvgDataUrl(inflated.bytes);
  return { svg, inflatedBytes: inflated.inflatedBytes };
}

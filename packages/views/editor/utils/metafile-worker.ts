// Dedicated worker entry for converting Word metafile images. Runs off the
// main thread so a slow or hostile metafile can be terminated by the page.
import { convertMetafileBytes } from "./metafile-convert";
import { PreviewBudgetExceededError } from "./zip-budget";
import type { MetafileWorkerRequest, MetafileWorkerResponse } from "./metafile";

const scope = self as unknown as {
  onmessage: ((event: MessageEvent<MetafileWorkerRequest>) => void) | null;
  postMessage: (message: MetafileWorkerResponse) => void;
};

scope.onmessage = async (event) => {
  const { id, bytes, maxBytes } = event.data;
  try {
    const result = await convertMetafileBytes(bytes, maxBytes);
    scope.postMessage({ id, ok: true, svg: result.svg, inflatedBytes: result.inflatedBytes });
  } catch (error) {
    scope.postMessage({
      id,
      ok: false,
      reason: error instanceof PreviewBudgetExceededError ? "budget" : "error",
    });
  }
};

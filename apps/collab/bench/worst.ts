import "../src/dom";
import { createDocumentCodec } from "@multica/views/editor/schema/codec";
import { worstCases, inlineHtml64k } from "./fixtures";
(worstCases as Record<string, string>).inline_html64k = inlineHtml64k;
const codec = createDocumentCodec();
for (const [name, md] of Object.entries(worstCases)) {
  const xs: number[] = [];
  for (let i = 0; i < 4; i++) {
    const t = performance.now();
    const y = codec.createYDoc(md);
    xs.push(performance.now() - t);
    if (i === 0) {
      const t2 = performance.now();
      codec.ydocToMarkdown(y);
      console.log(name, "serialize ms", (performance.now() - t2).toFixed(1));
    }
  }
  console.log(name, [...md].length, "chars, createYDoc ms:", xs.map((x) => x.toFixed(0)).join(" "));
}

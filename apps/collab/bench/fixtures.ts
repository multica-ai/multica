/**
 * Deterministic documents for the collab benchmarks (MUL-10675).
 *
 * - small:   a short issue description (~1.5K chars)
 * - normal:  a typical doc (~8K chars): headings, marks, lists, tasks, code,
 *            a table, mentions, math, links
 * - md64k:   the same mix repeated up to ~64K chars (the content cap)
 * - html64k: ~64K chars that are mostly raw HTML (tables, styled spans,
 *            nested divs): the worst case for the codec, which parses HTML
 *            in Markdown through a DOM
 */
export const MAX_CHARS = 65_536;

function rng(seed: number) {
  let s = seed >>> 0;
  return () => {
    s = (s * 1664525 + 1013904223) >>> 0;
    return s / 2 ** 32;
  };
}

const WORDS =
  "agent issue review merge runtime daemon workspace sync latency socket document revision ticket presence editor schema markdown table task deploy rollback shard replica cache queue worker budget release migration index gateway billing node cluster 协作 实时 文档 编辑 合并 版本 权限 延迟".split(
    " ",
  );

function sentence(r: () => number, n = 8 + Math.floor(r() * 10)): string {
  const words: string[] = [];
  for (let i = 0; i < n; i++) words.push(WORDS[Math.floor(r() * WORDS.length)]!);
  const s = words.join(" ");
  return s[0]!.toUpperCase() + s.slice(1) + ".";
}

function richParagraph(r: () => number): string {
  const parts = [sentence(r), `**${sentence(r, 3)}**`, sentence(r), `*${sentence(r, 2)}*`, `\`code_${Math.floor(r() * 99)}\``, sentence(r)];
  if (r() < 0.4) parts.push(`[link](https://example.com/${Math.floor(r() * 1e6)})`);
  if (r() < 0.3) parts.push(`[@Ada](mention://member/11111111-1111-1111-1111-111111111111)`);
  if (r() < 0.2) parts.push(`==highlight ${Math.floor(r() * 9)}==`);
  if (r() < 0.2) parts.push(`$x_${Math.floor(r() * 9)}^2$`);
  return parts.join(" ");
}

function section(r: () => number, i: number): string {
  const out: string[] = [];
  out.push(`## Section ${i}: ${sentence(r, 3).replace(/\.$/, "")}`);
  out.push(richParagraph(r));
  out.push(richParagraph(r));
  out.push(["- " + sentence(r), "- " + sentence(r), "   - " + sentence(r), "- " + sentence(r)].join("\n"));
  out.push(["1. " + sentence(r), "2. " + sentence(r), "3. " + sentence(r)].join("\n"));
  out.push(["- [ ] " + sentence(r, 4), "- [x] " + sentence(r, 4)].join("\n"));
  if (i % 2 === 0) {
    out.push("```go\nfunc handle" + i + "(w http.ResponseWriter, r *http.Request) {\n\tw.WriteHeader(200)\n}\n```");
  }
  if (i % 3 === 0) {
    out.push(
      ["| Name | Value | Note |", "| --- | --- | --- |", `| a${i} | ${i * 3} | ${sentence(r, 3)} |`, `| b${i} | ${i * 7} | ${sentence(r, 3)} |`].join("\n"),
    );
  }
  if (i % 4 === 0) out.push(`> ${sentence(r)}`);
  if (i % 5 === 0) out.push("$$\n\\int_0^1 x^2 dx = \\frac{1}{3}\n$$");
  return out.join("\n\n");
}

function build(seed: number, target: number, piece: (r: () => number, i: number) => string, header = ""): string {
  const r = rng(seed);
  const parts: string[] = header ? [header] : [];
  let len = header.length;
  for (let i = 1; ; i++) {
    const next = piece(r, i);
    if (len + next.length + 2 > target) break;
    parts.push(next);
    len += next.length + 2;
  }
  return parts.join("\n\n");
}

function htmlBlock(r: () => number, i: number): string {
  const rows: string[] = [];
  for (let k = 0; k < 4; k++) {
    rows.push(
      `<tr><td style="padding:4px;border:1px solid #ddd"><span style="color:#c00;font-weight:bold">${sentence(r, 3)}</span></td><td><a href="https://example.com/${i}/${k}">${sentence(r, 2)}</a></td><td><em>${sentence(r, 4)}</em></td></tr>`,
    );
  }
  return [
    `<div class="section" id="s${i}" style="margin:8px 0">`,
    `<h3>Block ${i}</h3>`,
    `<p>${sentence(r)} <strong>${sentence(r, 3)}</strong> <span style="background:#ff0">${sentence(r, 2)}</span> ${sentence(r)}</p>`,
    `<table><thead><tr><th>Key</th><th>Link</th><th>Note</th></tr></thead><tbody>${rows.join("")}</tbody></table>`,
    `<ul><li>${sentence(r)}</li><li><code>v${i}</code> ${sentence(r)}</li></ul>`,
    `</div>`,
  ].join("\n");
}

export const fixtures = {
  small: build(1, 1_500, section, "Short issue description with a [@Bob](mention://member/22222222-2222-2222-2222-222222222222) mention."),
  normal: build(2, 8_000, section, "# Design notes\n\nA typical document."),
  // Its canonical form (what a save stores) is a little longer than the
  // source: keep it under the cap.
  md64k: build(3, MAX_CHARS - 2_500, section, "# Long doc"),
  html64k: build(4, MAX_CHARS - 200, htmlBlock, "# Imported page"),
};

export type FixtureName = keyof typeof fixtures;

/** Worst cases for the codec: no blank line anywhere, so the chunked parser
 *  cannot split the source and marked/happy-dom see one 64K token. */
export const worstCases = {
  html64k_one_block: fixtures.html64k.replace(/\n\n+/g, "\n"),
  text64k_one_paragraph: build(5, MAX_CHARS - 200, (r) => sentence(r)).replace(/\n\n+/g, "\n"),
};

/** Raw HTML inline in Markdown paragraphs: each inline tag is its own HTML
 *  token for the codec. */
export const inlineHtml64k = build(
  6,
  MAX_CHARS - 200,
  (r) =>
    `${sentence(r, 4)} <span style="color:#c00">${sentence(r, 2)}</span> and <b>${sentence(r, 2)}</b> then <a href="https://example.com">${sentence(r, 1)}</a> <br> <i>${sentence(r, 2)}</i>`,
);

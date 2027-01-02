// @vitest-environment node
import { describe, expect, it } from "vitest";
import { plainTriggerSummary } from "./task-run-labels";

const IMAGE = "[Image]";

describe("plainTriggerSummary", () => {
  it("decodes the entities the editor escapes", () => {
    expect(plainTriggerSummary("@Lambda fix conflicts &amp; ci", IMAGE)).toBe(
      "@Lambda fix conflicts & ci",
    );
    expect(plainTriggerSummary("a &lt;b&gt; &quot;c&quot; &#39;d&#39;", IMAGE)).toBe(
      `a <b> "c" 'd'`,
    );
  });

  it("decodes in one pass, so an escaped entity reads as typed", () => {
    expect(plainTriggerSummary("write &amp;lt; for <", IMAGE)).toBe("write &lt; for <");
  });

  it("replaces a whole image with the image label", () => {
    expect(
      plainTriggerSummary("![CleanShot.png](https://example.com/a.png) 这里的间距不对", IMAGE),
    ).toBe("[Image] 这里的间距不对");
  });

  it("replaces an image the snapshot cut mid-way", () => {
    // The server cuts at ~200 runes and appends "…", usually inside the URL.
    expect(
      plainTriggerSummary("看看这个 ![CleanShot 2026-09-26 at 23.25.40@2x.png](https://multica-app.example/api/attach…", IMAGE),
    ).toBe("看看这个 [Image]");
    expect(plainTriggerSummary("![CleanShot 2026-09-26 at 23.2…", IMAGE)).toBe("[Image]");
  });

  it("keeps a link's text and a mention's name", () => {
    expect(
      plainTriggerSummary("@[docs](https://example.com) and [@Lambda](mention://agent/abc) please", IMAGE),
    ).toBe("@docs and @Lambda please");
    expect(plainTriggerSummary("see [the spec](https://example.com/very/lo…", IMAGE)).toBe(
      "see the spec…",
    );
  });

  it("reads an annotated reply's location line as plain text", () => {
    expect(
      plainTriggerSummary("**src/api/client&#46;ts** · lines 6–7 &#40;after&#41; · run 3f35e5f2\n\n> const res &#61; await", IMAGE),
    ).toBe("src/api/client.ts · lines 6–7 (after) · run 3f35e5f2 > const res = await");
    expect(plainTriggerSummary("a&#x2E;b and &#0; and &#xD800; stay", IMAGE)).toBe("a.b and &#0; and &#xD800; stay");
    expect(plainTriggerSummary("2 * 3 * 4 and snake_case_name", IMAGE)).toBe("2 * 3 * 4 and snake_case_name");
  });

  it("collapses whitespace into one line", () => {
    expect(plainTriggerSummary("  first   line\n\nsecond ", IMAGE)).toBe("first line second");
  });
});

// Scenario for scripts/motion/capture.mjs: a closed question card's row opening
// to its questions and closing again (`CollapsedQuestion` in
// packages/views/issues/components/agent-question-card.tsx, MUL-11760).
//
// Needs an issue with an agent question card on it. Post one as the fixture
// agent (see the multica-local-dev skill, "Run the CLI as an Agent"), then:
//
//   make env-exec ARGS="-- node scripts/motion/capture.mjs scripts/motion/question-card-disclosure.mjs --out ../motion/question-card"
//
// The scenario dismisses the first open question it finds and adds a comment
// below it, so the block below has something to move. It covers normal motion,
// OS `prefers-reduced-motion: reduce`, and the Appearance Reduce motion switch.

const ROW = '[data-testid="agent-question-dismissed"]';
const TRIGGER = `${ROW} > button[aria-expanded]`;

const PASSES = [
  { name: "motion", options: {} },
  { name: "system reduced motion", options: { reducedMotion: true }, reduced: true },
  {
    name: "Appearance Reduce motion",
    options: { storage: { multica_appearance: JSON.stringify({ state: { reduceMotion: true }, version: 0 }) } },
    reduced: true,
  },
];

async function prepare(api) {
  const res = await api("GET", "/api/issues?limit=50");
  const issues = Array.isArray(res) ? res : (res?.issues ?? res?.items ?? []);
  for (const issue of issues) {
    const timeline = await api("GET", `/api/issues/${issue.id}/timeline`).catch(() => null);
    const entries = Array.isArray(timeline) ? timeline : (timeline?.entries ?? timeline?.items ?? []);
    const question = entries.find((e) => e.type === "comment" && e.question?.questions?.length && !e.deleted_at);
    if (!question) continue;
    if (!question.question_answered_at) {
      await api("POST", `/api/comments/${question.id}/question-dismiss`);
      await api("POST", `/api/issues/${issue.id}/comments`, {
        content: "Let's talk the pricing through before picking anything.",
      });
    }
    const after = entries.filter((e) => e.type === "comment" && e.created_at > question.created_at && !e.parent_id);
    return { issue, question, below: after.length ? `#comment-${after[0].id}` : null };
  }
  throw new Error("no issue with an agent question found; post one as the fixture agent first");
}

async function openIssue(open, identifier, options) {
  const page = await open(`/issues/${identifier}`, options);
  const trigger = page.locator(TRIGGER).first();
  await trigger.waitFor({ timeout: 60000 });
  await trigger.scrollIntoViewIfNeeded();
  await page.waitForTimeout(1000);
  return { page, trigger };
}

export default async function questionCardDisclosure({ open, sample, record, check, checks, api }) {
  const { track, monotonic, animated, instant } = checks;
  let { issue, below } = await prepare(api);
  if (!below) ({ issue, below } = await prepare(api));
  const targets = { row: ROW, ...(below ? { below } : {}) };

  for (const pass of PASSES) {
    const { page, trigger } = await openIssue(open, issue.identifier, pass.options);
    for (const step of ["expand", "collapse"]) {
      const frames = await sample(page, `${pass.name}, ${step}`, targets, () => trigger.click(), { quietMs: 450 });
      const height = track(frames, "row", "h");
      const belowY = track(frames, "below", "y");
      check(`${pass.name}, ${step}: row height moves one way`, monotonic(height));
      if (below) check(`${pass.name}, ${step}: comment below moves one way`, monotonic(belowY));
      if (pass.reduced) {
        check(`${pass.name}, ${step}: row height lands in one frame`, instant(height));
      } else {
        check(`${pass.name}, ${step}: row height eases over several frames`, animated(height));
        if (below) check(`${pass.name}, ${step}: comment below eases, no jump`, animated(belowY));
      }
    }
  }

  const { page, trigger } = await openIssue(open, issue.identifier, { theme: "dark" });
  const box = await page.locator(ROW).first().boundingBox();
  const clip = {
    x: Math.max(0, box.x - 24),
    y: Math.max(0, box.y - 140),
    width: Math.min(900, box.width + 48),
    height: 420,
  };
  await record(page, "question-card-disclosure", clip, async () => {
    await page.waitForTimeout(300);
    await trigger.click();
    await page.waitForTimeout(800);
    await trigger.click();
    await page.waitForTimeout(600);
  });
}

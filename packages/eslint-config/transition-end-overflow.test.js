import assert from "node:assert/strict";
import { test } from "node:test";
import { fileURLToPath } from "node:url";
import { ESLint } from "eslint";

// The real packages/views config, where every motion/react disclosure lives.
const cwd = fileURLToPath(new URL("../../packages/views", import.meta.url));
const eslint = new ESLint({ cwd });

async function hits(filePath, source) {
  const [result] = await eslint.lintText(source, { filePath: `${cwd}/${filePath}` });
  return result.messages.filter(
    (m) => m.ruleId === "no-restricted-syntax" && m.message.includes("UI_CLIP_UNTIL_SETTLED"),
  ).length;
}

test("rejects overflow in a handwritten transitionEnd", async () => {
  const source = 'export const target = { height: "auto", transitionEnd: { overflow: "visible" } };\n';
  assert.equal(await hits("issues/components/motion.ts", source), 1);
  assert.equal(await hits("dev-toolbar/motion.tsx", source), 1);
});

test("allows the shared constant and other transitionEnd values", async () => {
  const source = [
    'import { UI_CLIP_UNTIL_SETTLED } from "@multica/ui/lib/motion";',
    'export const open = { height: "auto", ...UI_CLIP_UNTIL_SETTLED };',
    'export const hidden = { opacity: 0, transitionEnd: { display: "none" } };',
    "",
  ].join("\n");
  assert.equal(await hits("issues/components/motion.ts", source), 0);
});

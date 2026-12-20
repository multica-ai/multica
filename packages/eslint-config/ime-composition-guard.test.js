import assert from "node:assert/strict";
import { test } from "node:test";
import { fileURLToPath } from "node:url";
import { ESLint, Linter } from "eslint";
import tseslint from "typescript-eslint";
import imePlugin from "./ime-composition-guard.js";

const linter = new Linter();

function flagged(code) {
  const messages = linter.verify(
    code,
    [
      {
        files: ["**/*.tsx"],
        languageOptions: {
          parser: tseslint.parser,
          parserOptions: { ecmaFeatures: { jsx: true } },
        },
        plugins: { "multica-ime": imePlugin },
        rules: { "multica-ime/composition-guard": "error" },
      },
    ],
    "fixture.tsx",
  );
  const fatal = messages.find((m) => m.fatal);
  if (fatal) throw new Error(`fixture failed to parse: ${fatal.message}`);
  return messages.length > 0;
}

const FLAGGED = [
  ["Enter on a native input", '<input onKeyDown={(e) => { if (e.key === "Enter") save(); }} />'],
  ["Escape on Input", '<Input onKeyDown={(e) => { if (e.key === "Escape") cancel(); }} />'],
  ["literal on the left", '<Input onKeyDown={(e) => { if ("Enter" === e.key) save(); }} />'],
  ["negated check", '<Input onKeyDown={(e) => { if (e.key !== "Enter") return; save(); }} />'],
  ["Mod+Enter on Textarea", '<Textarea onKeyDown={(e) => { if (e.metaKey && e.key === "Enter") save(); }} />'],
  ["switch on key", '<textarea onKeyDown={(e) => { switch (e.key) { case "Escape": cancel(); } }} />'],
  ["function expression", '<InputGroupInput onKeyDown={function (e) { if (e.key === "Enter") save(); }} />'],
  ["CommandInput", '<CommandInput onKeyDown={(e) => { if (e.key === "Enter") pick(); }} />'],
  ["text type", '<input type="text" onKeyDown={(e) => { if (e.key === "Enter") save(); }} />'],
  ["dynamic type", '<input type={kind} onKeyDown={(e) => { if (e.key === "Enter") save(); }} />'],
  [
    "nativeEvent.isComposing alone misses Safari",
    '<Input onKeyDown={(e) => { if (e.key === "Enter" && !e.nativeEvent.isComposing) save(); }} />',
  ],
  [
    "named handler",
    'function Field() { function onKey(e) { if (e.key === "Enter") save(); } return <Input onKeyDown={onKey} />; }',
  ],
  [
    "guard on one branch only",
    '<Input onKeyDown={(e) => { if (e.key === "Escape") return; if (e.key === "Enter" && !isImeComposing(e)) save(); }} />',
  ],
  ["key list includes Escape", '<Input onKeyDown={(e) => { if (["Escape", "Tab"].includes(e.key)) return; e.stopPropagation(); }} />'],
  [
    "named handler with a key list",
    'function stopKeys(e) { if (["Escape", "ArrowDown"].includes(e.key)) return; e.stopPropagation(); }\n<Input onKeyDown={stopKeys} />',
  ],
  ["form-level Escape", '<form onKeyDown={(e) => { if (e.key === "Escape") close(); }} />'],
  [
    "guard return after the check",
    '<Input onKeyDown={(e) => { if (e.key === "Enter") save(); if (isImeComposing(e)) return; }} />',
  ],
  [
    "guard return in a sibling branch",
    '<Input onKeyDown={(e) => { if (open) { if (isImeComposing(e)) return; } if (e.key === "Enter") save(); }} />',
  ],
  [
    "useCallback handler",
    'function Field() { const onKey = useCallback((e) => { if (e.key === "Escape") cancel(); }, []); return <Input onKeyDown={onKey} />; }',
  ],
];

const ALLOWED = [
  [
    "shared guard",
    '<Input onKeyDown={(e) => { if (isImeComposing(e)) return; if (e.key === "Enter") save(); }} />',
  ],
  [
    "guard inside the condition",
    '<Input onKeyDown={(e) => { if (e.key === "Enter" && !isImeComposing(e)) save(); }} />',
  ],
  ["local guard helper", '<input onKeyDown={(e) => { if (isImeKey(e)) return; if (e.key === "Enter") save(); }} />'],
  [
    "composition ref",
    '<input onKeyDown={(e) => { if (isComposingRef.current) return; if (e.key === "Enter") save(); }} />',
  ],
  [
    "guarded named handler",
    'function Field() { const onKey = (e) => { if (isImeComposing(e)) return; if (e.key === "Enter") save(); }; return <Input onKeyDown={onKey} />; }',
  ],
  [
    "guard return block",
    '<Input onKeyDown={(e) => { if (isImeComposing(e)) { e.stopPropagation(); return; } if (["Escape", "Tab"].includes(e.key)) return; e.stopPropagation(); }} />',
  ],
  [
    "guard in the propagation condition",
    '<Input onKeyDown={(e) => { if (isImeComposing(e) || e.key !== "Escape") e.stopPropagation(); }} />',
  ],
  ["guarded form-level Escape", '<form onKeyDown={(e) => { if (e.key === "Escape" && !isImeComposing(e)) close(); }} />'],
  [
    "guard after stopPropagation",
    '<Input onKeyDown={(e) => { e.stopPropagation(); if (isImeComposing(e)) return; switch (e.key) { case "Enter": save(); } }} />',
  ],
  ["key list without Enter or Escape", '<Input onKeyDown={(e) => { if (["ArrowDown", "Tab"].includes(e.key)) next(); }} />'],
  ["other keys", '<Input onKeyDown={(e) => { if (e.key === "ArrowDown") next(); }} />'],
  ["non-text input type", '<input type="number" onKeyDown={(e) => { if (e.key === "Enter") save(); }} />'],
  ["Input with email type", '<Input type="email" onKeyDown={(e) => { if (e.key === "Enter") save(); }} />'],
  ["non-field element", '<div onKeyDown={(e) => { if (e.key === "Escape") close(); }} />'],
  ["button", '<button onKeyDown={(e) => { if (e.key === "Enter") go(); }} />'],
  ["delegating handler", "<Input onKeyDown={(e) => handleKey(e)} />"],
  ["handler from props", "<Input onKeyDown={props.onKeyDown} />"],
  ["imported handler", 'import { onKey } from "./keys";\n<Input onKeyDown={onKey} />'],
];

for (const [name, code] of FLAGGED) {
  test(`flags ${name}`, () => assert.equal(flagged(code), true));
}

for (const [name, code] of ALLOWED) {
  test(`allows ${name}`, () => assert.equal(flagged(code), false));
}

test("the shared React config turns the rule on", async () => {
  const eslint = new ESLint({ cwd: fileURLToPath(new URL("../views", import.meta.url)) });
  const [result] = await eslint.lintText(
    'export const A = () => <input onKeyDown={(e) => { if (e.key === "Enter") e.preventDefault(); }} />;\n',
    { filePath: "fixture.tsx" },
  );
  assert.equal(result.messages.filter((m) => m.ruleId === "multica-ime/composition-guard").length, 1);
});

import assert from "node:assert/strict";
import { test } from "node:test";
import { Linter } from "eslint";
import tseslint from "typescript-eslint";
import { NO_RAW_CHECKBOX } from "./raw-checkbox.js";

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
        rules: { "no-restricted-syntax": ["error", NO_RAW_CHECKBOX] },
      },
    ],
    "fixture.tsx",
  );
  const fatal = messages.find((m) => m.fatal);
  if (fatal) throw new Error(`fixture failed to parse: ${fatal.message}`);
  return messages.length > 0;
}

const FLAGGED = [
  ["string attribute", '<input type="checkbox" checked={checked} />'],
  ["expression literal", "<input type={'checkbox'} />"],
  ["template literal", "<input type={`checkbox`} />"],
];

const ALLOWED = [
  ["design-system Checkbox", "<Checkbox checked={checked} />"],
  ["text input", '<input type="text" />'],
  ["radio input", '<input type="radio" />'],
  ["dynamic input type", "<input type={type} />"],
];

for (const [name, code] of FLAGGED) {
  test(`flags bare checkbox (${name})`, () => assert.equal(flagged(code), true));
}

for (const [name, code] of ALLOWED) {
  test(`allows ${name}`, () => assert.equal(flagged(code), false));
}

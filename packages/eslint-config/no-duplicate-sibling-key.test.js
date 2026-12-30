import assert from "node:assert/strict";
import { test } from "node:test";
import { fileURLToPath } from "node:url";
import { ESLint, Linter } from "eslint";
import tseslint from "typescript-eslint";
import reactKeysPlugin from "./no-duplicate-sibling-key.js";

const linter = new Linter();

function lint(code) {
  const messages = linter.verify(
    code,
    [
      {
        files: ["**/*.tsx"],
        languageOptions: {
          parser: tseslint.parser,
          parserOptions: { ecmaFeatures: { jsx: true } },
        },
        plugins: { "multica-react": reactKeysPlugin },
        rules: { "multica-react/no-duplicate-sibling-key": "error" },
      },
    ],
    "fixture.tsx",
  );
  const fatal = messages.find((m) => m.fatal);
  if (fatal) throw new Error(`fixture failed to parse: ${fatal.message}`);
  return messages;
}

const FLAGGED = [
  [
    "adjacent conditional siblings sharing key={user.id}",
    `<div>
      {profileEnabled && user && <Profile key={user.id} userId={user.id} />}
      {settingsEnabled && user && <Settings key={user.id} userId={user.id} />}
    </div>`,
  ],
  [
    "static sibling followed by ternary branches sharing key={session}",
    `<div>
      <Banner key={session} />
      {tab === "a" ? <TabA key={session} /> : tab === "b" ? <TabB key={session} /> : <TabC key={session + tab} />}
    </div>`,
  ],
  [
    "duplicate string literal keys",
    `<div><A key="same" /><B key="same" /></div>`,
  ],
  [
    "string literal vs expression string literal vs template literal",
    `<div><A key="x" /><B key={"x"} /><C key={\`x\`} /></div>`,
  ],
  [
    "numeric literal vs equivalent string literal",
    `<div><A key={1} /><B key="1" /></div>`,
  ],
  [
    "whitespace differences in identical expressions",
    `<div><A key={user.id} /><B key={ user.id } /></div>`,
  ],
  [
    "duplicate keys inside a JSX fragment",
    `<><A key={id} /><B key={id} /></>`,
  ],
  [
    "duplicate keys inside a static JSX array",
    `const items = [<A key={id} />, <B key={id} />];`,
  ],
  [
    "nullish coalescing fallback sharing key with earlier sibling",
    `<div><A key={id} />{override ?? <B key={id} />}</div>`,
  ],
];

const ALLOWED = [
  ["separate function calls", `<><A key={nextId()} /><B key={nextId()} /></>`],
  ["separate increments", `<><A key={index++} /><B key={index++} /></>`],
  [
    "prefixed sibling keys",
    `<div>
      {profileEnabled && user && <Profile key={\`profile:\${user.id}\`} userId={user.id} />}
      {settingsEnabled && user && <Settings key={\`settings:\${user.id}\`} userId={user.id} />}
    </div>`,
  ],
  [
    "prefixed alert bar and ternary sections",
    `<div>
      <Banner key={\`banner:\${session}\`} />
      {tab === "a" ? <TabA key={\`a:\${session}\`} /> : <TabB key={\`b:\${session}\`} />}
    </div>`,
  ],
  [
    "mutually exclusive ternary branches in the same sibling slot",
    `<div>{ready ? <Ready key={id} /> : <Loading key={id} />}</div>`,
  ],
  [
    "mutually exclusive logical fallback in the same sibling slot",
    `<div>{<A key={id} /> || <B key={id} />}</div>`,
  ],
  [
    "same key in different parent elements",
    `<div><div><A key={id} /></div><div><B key={id} /></div></div>`,
  ],
  [
    "same key inside separate sibling fragments",
    `<div><><A key={id} /></><><B key={id} /></></div>`,
  ],
  [
    "separate sibling map calls using item.id",
    `<div>
      {pinned.map((item) => <Row key={item.id} />)}
      {unpinned.map((item) => <Row key={item.id} />)}
    </div>`,
  ],
];

for (const [name, code] of FLAGGED) {
  test(`flags ${name}`, () => {
    const messages = lint(code);
    assert.ok(messages.length > 0, `expected lint error for: ${name}`);
  });
}

for (const [name, code] of ALLOWED) {
  test(`allows ${name}`, () => {
    const messages = lint(code);
    assert.equal(messages.length, 0, `unexpected lint error for ${name}: ${messages.map((m) => m.message).join("; ")}`);
  });
}

test("the shared React config turns the rule on", async () => {
  const eslint = new ESLint({ cwd: fileURLToPath(new URL("../views", import.meta.url)) });
  const [result] = await eslint.lintText(
    "export const A = ({ id }: { id: string }) => <div><span key={id} /><span key={id} /></div>;\n",
    { filePath: "fixture.tsx" },
  );
  assert.equal(
    result.messages.filter((m) => m.ruleId === "multica-react/no-duplicate-sibling-key").length,
    1,
  );
});

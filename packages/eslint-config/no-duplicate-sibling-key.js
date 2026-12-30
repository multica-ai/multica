// Compare explicit keys in different child positions. Alternatives within
// one position never render together, even when both have the same key.
function attributeName(attr) {
  return attr.type === "JSXAttribute" && attr.name.type === "JSXIdentifier"
    ? attr.name.name
    : null;
}

function unwrapExpr(node) {
  let current = node;
  while (
    current &&
    (current.type === "ParenthesizedExpression" ||
      current.type === "TSAsExpression" ||
      current.type === "TSSatisfiesExpression" ||
      current.type === "TSNonNullExpression" ||
      current.type === "TSTypeAssertion")
  ) {
    current = current.expression;
  }
  return current;
}

function staticPrimitive(node) {
  const expr = unwrapExpr(node);
  if (!expr) return null;
  if (expr.type === "Literal" && (typeof expr.value === "string" || typeof expr.value === "number")) {
    return String(expr.value);
  }
  if (expr.type === "TemplateLiteral" && expr.expressions.length === 0) {
    return expr.quasis[0]?.value?.cooked ?? null;
  }
  return null;
}

function canonicalKey(attr, sourceCode) {
  const value = attr.value;
  if (!value) return null;
  if (value.type === "Literal" && typeof value.value === "string") {
    return { id: `lit:${value.value}`, display: JSON.stringify(value.value) };
  }
  if (value.type !== "JSXExpressionContainer" || value.expression.type === "JSXEmptyExpression") {
    return null;
  }
  const expr = unwrapExpr(value.expression);
  if (!expr) return null;
  const primitive = staticPrimitive(expr);
  if (primitive !== null) {
    return { id: `lit:${primitive}`, display: JSON.stringify(primitive) };
  }
  // Identical calls and increments can produce distinct keys at runtime.
  if (!["Identifier", "MemberExpression", "TemplateLiteral", "BinaryExpression", "ChainExpression"].includes(expr.type)) return null;
  const tokens = sourceCode.getTokens(expr).map((t) => t.value);
  if (tokens.some((t) => ["++", "--", "(", "="].includes(t))) return null;
  if (tokens.length === 0) return null;
  return { id: `expr:${tokens.join(" ")}`, display: sourceCode.getText(expr).replace(/\s+/g, " ") };
}

function collectSlotKeys(node, sourceCode, out) {
  if (!node) return;
  switch (node.type) {
    case "JSXElement": {
      const keyAttr = node.openingElement.attributes.find((a) => attributeName(a) === "key");
      if (keyAttr) {
        const key = canonicalKey(keyAttr, sourceCode);
        if (key) out.push({ attr: keyAttr, ...key });
      }
      return;
    }
    case "JSXExpressionContainer":
      collectSlotKeys(node.expression, sourceCode, out);
      return;
    case "ParenthesizedExpression":
    case "TSAsExpression":
    case "TSSatisfiesExpression":
    case "TSNonNullExpression":
    case "TSTypeAssertion":
      collectSlotKeys(node.expression, sourceCode, out);
      return;
    case "ConditionalExpression":
      // Both branches occupy the same sibling slot (mutually exclusive with
      // each other, but each can coexist with other sibling slots).
      collectSlotKeys(node.consequent, sourceCode, out);
      collectSlotKeys(node.alternate, sourceCode, out);
      return;
    case "LogicalExpression":
      if (node.operator !== "&&") {
        collectSlotKeys(node.left, sourceCode, out);
      }
      collectSlotKeys(node.right, sourceCode, out);
      return;
    default:
      return;
  }
}

function checkSiblingSlots(children, sourceCode, context) {
  const seen = new Set();
  for (const child of children) {
    if (!child) continue;
    const slotKeys = [];
    collectSlotKeys(child, sourceCode, slotKeys);
    if (slotKeys.length === 0) continue;

    for (const entry of slotKeys) {
      if (seen.has(entry.id)) {
        context.report({
          node: entry.attr,
          messageId: "duplicate",
          data: { key: entry.display },
        });
      }
    }
    for (const entry of slotKeys) {
      seen.add(entry.id);
    }
  }
}

const noDuplicateSiblingKey = {
  meta: {
    type: "problem",
    docs: {
      description:
        "Disallow sibling JSX elements under the same parent from sharing the same explicit `key`.",
    },
    schema: [],
    messages: {
      duplicate:
        "Duplicate sibling JSX key {{key}}. Give each sibling a unique key.",
    },
  },
  create(context) {
    const sourceCode = context.sourceCode;
    return {
      JSXElement(node) {
        checkSiblingSlots(node.children, sourceCode, context);
      },
      JSXFragment(node) {
        checkSiblingSlots(node.children, sourceCode, context);
      },
      ArrayExpression(node) {
        checkSiblingSlots(node.elements, sourceCode, context);
      },
    };
  },
};

export default {
  meta: { name: "@multica/eslint-config/multica-react" },
  rules: { "no-duplicate-sibling-key": noDuplicateSiblingKey },
};

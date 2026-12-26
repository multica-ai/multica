// While a CJK input method is composing, Enter picks a candidate and Escape
// dismisses the candidate list: those keys belong to the IME. A text field's
// onKeyDown that submits on Enter or cancels on Escape must step aside until
// composition ends, or it saves half-typed pinyin, advances a step, or throws
// the draft away.
//
// The rule checks onKeyDown on text fields (`input`, `textarea` and the
// design-system inputs) and on forms, which see every key their fields get.
// Each check of `.key` against "Enter" or "Escape" (`===`, `switch`, or
// `[...].includes(event.key)`) must be covered by the shared guard,
// `isImeComposing(event)` from @multica/core/utils, or a local helper whose
// name mentions "Ime" or "Composing": either an `if (guard) return;` earlier
// in an enclosing block, or the guard in the same condition. Guarding one
// branch does not cover another. A read of `event.nativeEvent.isComposing`
// alone does not count:
// Safari clears that flag on the Enter that confirms a candidate, which is why
// the shared guard also checks `keyCode === 229`. A field that tracks
// composition itself through a ref (`isComposingRef`) counts as guarded.
//
// Handlers are followed when written inline or passed by name to a function
// in the same file (including one wrapped in useCallback). A handler that
// delegates to another function is not followed.
//
// Registered by the shared React config, so every package that extends it
// gets the rule without repeating it.

const TEXT_FIELDS = new Set([
  "input",
  "textarea",
  "Input",
  "Textarea",
  "InputGroupInput",
  "InputGroupTextarea",
  "CommandInput",
  // A form-level handler sees every key typed into its fields.
  "form",
]);
// IME only composes into free text; these input types never see it.
const TEXT_INPUT_TYPES = new Set(["text", "search"]);
const COMPOSITION_KEYS = new Set(["Enter", "Escape"]);
const GUARD_NAME = /Ime|Composing/;

function attributeName(attr) {
  return attr.type === "JSXAttribute" && attr.name.type === "JSXIdentifier"
    ? attr.name.name
    : null;
}

function staticString(value) {
  if (!value) return null;
  if (value.type === "Literal") return typeof value.value === "string" ? value.value : null;
  if (value.type === "JSXExpressionContainer") return staticString(value.expression);
  if (value.type === "TemplateLiteral" && value.expressions.length === 0) {
    return value.quasis[0].value.cooked;
  }
  return null;
}

function isTextField(opening) {
  if (opening.name.type !== "JSXIdentifier" || !TEXT_FIELDS.has(opening.name.name)) return false;
  const type = opening.attributes.find((a) => attributeName(a) === "type");
  if (!type) return true;
  const value = staticString(type.value);
  // A dynamic type may well be "text".
  return value === null || TEXT_INPUT_TYPES.has(value);
}

function isFunction(node) {
  return node?.type === "ArrowFunctionExpression" || node?.type === "FunctionExpression";
}

// The function an `onKeyDown={handleKeyDown}` reference points at, when it is
// declared in this file.
function resolveHandler(identifier, sourceCode) {
  let scope = sourceCode.getScope(identifier);
  while (scope) {
    const variable = scope.set.get(identifier.name);
    if (variable) {
      const def = variable.defs[0];
      if (!def) return null;
      if (def.node.type === "FunctionDeclaration") return def.node;
      if (def.node.type !== "VariableDeclarator") return null;
      const init = def.node.init;
      if (isFunction(init)) return init;
      // useCallback(fn, deps) and similar wrappers.
      if (init?.type === "CallExpression" && isFunction(init.arguments[0])) return init.arguments[0];
      return null;
    }
    scope = scope.upper;
  }
  return null;
}

function handlerOf(attr, sourceCode) {
  const value = attr.value;
  if (value?.type !== "JSXExpressionContainer") return null;
  const expression = value.expression;
  if (isFunction(expression)) return expression;
  if (expression.type === "Identifier") return resolveHandler(expression, sourceCode);
  return null;
}

function isKeyRead(node) {
  return (
    node.type === "MemberExpression" &&
    !node.computed &&
    node.property.type === "Identifier" &&
    node.property.name === "key"
  );
}

function isCompositionKey(node) {
  return node?.type === "Literal" && COMPOSITION_KEYS.has(node.value);
}

function calleeName(callee) {
  if (callee.type === "Identifier") return callee.name;
  if (callee.type === "MemberExpression" && !callee.computed && callee.property.type === "Identifier") {
    return callee.property.name;
  }
  return null;
}

// `["Escape", "Tab"].includes(event.key)`
function isKeyListCheck(node) {
  const callee = node.callee;
  return (
    callee.type === "MemberExpression" &&
    !callee.computed &&
    callee.property.type === "Identifier" &&
    callee.property.name === "includes" &&
    callee.object.type === "ArrayExpression" &&
    callee.object.elements.some(isCompositionKey) &&
    node.arguments.length === 1 &&
    isKeyRead(node.arguments[0])
  );
}

function walk(node, visitorKeys, enter, parent = null) {
  if (!node || typeof node.type !== "string") return;
  if (enter(node, parent) === false) return;
  for (const key of visitorKeys[node.type] ?? []) {
    const child = node[key];
    if (Array.isArray(child)) child.forEach((c) => walk(c, visitorKeys, enter, node));
    else walk(child, visitorKeys, enter, node);
  }
}

function containsGuard(node, visitorKeys) {
  let found = false;
  walk(node, visitorKeys, (n) => {
    if (found) return false;
    if (n.type === "CallExpression") {
      const name = calleeName(n.callee);
      if (name && GUARD_NAME.test(name)) found = true;
    } else if (n.type === "MemberExpression" && !n.computed) {
      // `event.nativeEvent.isComposing` names a property, not a guard.
      if (containsGuard(n.object, visitorKeys)) found = true;
      return false;
    } else if (n.type === "Identifier" && /Composing/.test(n.name)) {
      // A ref or flag the field maintains from composition events.
      found = true;
    }
  });
  return found;
}

// `if (guard) return;` or `if (guard) { ...; return; }`
function isGuardReturn(node, visitorKeys) {
  if (node.type !== "IfStatement" || !containsGuard(node.test, visitorKeys)) return false;
  const exit = node.consequent;
  if (exit.type === "ReturnStatement") return true;
  return exit.type === "BlockStatement" && exit.body.at(-1)?.type === "ReturnStatement";
}

// Every Enter/Escape check must be covered by the guard: either a guard
// return earlier in an enclosing block, or a guard in the same condition
// (`key === "Enter" && !isImeComposing(event)`). One guarded branch does not
// cover another.
function unguardedKeyCheck(fn, visitorKeys) {
  const parents = new Map();
  const checks = [];
  const guardReturns = [];
  walk(fn.body, visitorKeys, (node, parent) => {
    parents.set(node, parent);
    if (isGuardReturn(node, visitorKeys)) guardReturns.push(node);
    if (
      (node.type === "BinaryExpression" &&
        ["===", "==", "!==", "!="].includes(node.operator) &&
        ((isKeyRead(node.left) && isCompositionKey(node.right)) ||
          (isKeyRead(node.right) && isCompositionKey(node.left)))) ||
      (node.type === "CallExpression" && isKeyListCheck(node)) ||
      (node.type === "SwitchStatement" &&
        isKeyRead(node.discriminant) &&
        node.cases.some((c) => isCompositionKey(c.test)))
    ) {
      checks.push(node);
    }
  });
  const within = (node, ancestor) => {
    for (let n = node; n; n = parents.get(n)) if (n === ancestor) return true;
    return false;
  };
  const covered = (check) => {
    let condition = check;
    while (["LogicalExpression", "UnaryExpression"].includes(parents.get(condition)?.type)) {
      condition = parents.get(condition);
    }
    if (condition !== check && containsGuard(condition, visitorKeys)) return true;
    return guardReturns.some(
      (guard) => guard.range[1] <= check.range[0] && within(check, parents.get(guard) ?? fn.body),
    );
  };
  return checks.find((check) => !covered(check)) ?? null;
}

const compositionGuard = {
  meta: {
    type: "problem",
    docs: {
      description:
        "Require text-field Enter/Escape key handlers to ignore keys pressed during IME composition.",
    },
    schema: [],
    messages: {
      unguarded:
        "This text field handles Enter/Escape without an IME guard: Chinese and Japanese users press those keys to pick or dismiss candidates, so the handler commits half-typed text or drops the draft. Start the handler with `if (isImeComposing(event)) return;` from @multica/core/utils (in a package that cannot import core, a local helper named for IME or composition counts).",
    },
  },
  create(context) {
    const sourceCode = context.sourceCode;
    const visitorKeys = sourceCode.visitorKeys;
    return {
      JSXAttribute(attr) {
        if (attributeName(attr) !== "onKeyDown") return;
        if (!isTextField(attr.parent)) return;
        const handler = handlerOf(attr, sourceCode);
        if (!handler) return;
        if (unguardedKeyCheck(handler, visitorKeys)) {
          context.report({ node: attr, messageId: "unguarded" });
        }
      },
    };
  },
};

export default {
  meta: { name: "@multica/eslint-config/ime" },
  rules: { "composition-guard": compositionGuard },
};

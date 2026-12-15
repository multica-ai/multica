// While a CJK input method is composing, Enter picks a candidate and Escape
// dismisses the candidate list: those keys belong to the IME. A text field's
// onKeyDown that submits on Enter or cancels on Escape must step aside until
// composition ends, or it saves half-typed pinyin, advances a step, or throws
// the draft away.
//
// The rule checks onKeyDown on text fields (`input`, `textarea` and the
// design-system inputs). When the handler compares `.key` with "Enter" or
// "Escape", it must also call the shared guard, `isImeComposing(event)` from
// @multica/core/utils, or a local helper whose name mentions "Ime" or
// "Composing". A read of `event.nativeEvent.isComposing` alone does not count:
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

function scan(fn, visitorKeys) {
  let handlesKey = false;
  let guarded = false;
  const visit = (node) => {
    if (!node || typeof node.type !== "string") return;
    switch (node.type) {
      case "BinaryExpression":
        if (
          ["===", "==", "!==", "!="].includes(node.operator) &&
          ((isKeyRead(node.left) && isCompositionKey(node.right)) ||
            (isKeyRead(node.right) && isCompositionKey(node.left)))
        ) {
          handlesKey = true;
        }
        break;
      case "SwitchStatement":
        if (isKeyRead(node.discriminant) && node.cases.some((c) => isCompositionKey(c.test))) {
          handlesKey = true;
        }
        break;
      case "CallExpression": {
        const name = calleeName(node.callee);
        if (name && GUARD_NAME.test(name)) guarded = true;
        break;
      }
      case "MemberExpression":
        // `event.nativeEvent.isComposing` names a property, not a guard.
        if (!node.computed) {
          visit(node.object);
          return;
        }
        break;
      case "Identifier":
        // A ref or flag the field maintains from composition events.
        if (/Composing/.test(node.name)) guarded = true;
        break;
    }
    for (const key of visitorKeys[node.type] ?? []) {
      const child = node[key];
      if (Array.isArray(child)) child.forEach(visit);
      else visit(child);
    }
  };
  visit(fn.body);
  return { handlesKey, guarded };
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
        "This text field handles Enter/Escape without an IME guard: Chinese and Japanese users press those keys to pick or dismiss candidates, so the handler commits half-typed text or drops the draft. Start the handler with `if (isImeComposing(event)) return;` from @multica/core/utils.",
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
        const { handlesKey, guarded } = scan(handler, visitorKeys);
        if (handlesKey && !guarded) context.report({ node: attr, messageId: "unguarded" });
      },
    };
  },
};

export default {
  meta: { name: "@multica/eslint-config/ime" },
  rules: { "composition-guard": compositionGuard },
};

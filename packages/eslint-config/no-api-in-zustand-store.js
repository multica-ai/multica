// Enforces the state boundary: among Zustand stores in packages/core, only
// auth/store.ts may call `api.*` directly. Other server interactions belong
// in TanStack Query queries/mutations.
const ZUSTAND_SOURCES = new Set(["zustand", "zustand/vanilla"]);
const STORE_FACTORIES = new Set(["create", "createStore"]);

const noApiInZustandStoreRule = {
  meta: {
    type: "problem",
    docs: {
      description:
        "Disallow direct `api.*` calls inside Zustand store creators outside auth/store.ts.",
    },
    schema: [],
    messages: {
      noApiInStore:
        "Zustand stores must not call `api.*` directly (except auth/store.ts). Move server interactions to TanStack Query queries or mutations.",
    },
  },
  create(context) {
    const storeFactoryLocals = new Set();
    let zustandStoreDepth = 0;

    function isStoreCreatorCall(node) {
      // Matches `create(...)`, `create<T>()(...)`, `createStore(...)`, `createStore<T>()(...)`.
      const callee = node.callee;
      if (callee.type === "Identifier" && storeFactoryLocals.has(callee.name)) {
        return node.arguments.length > 0;
      }
      if (
        callee.type === "CallExpression" &&
        callee.callee.type === "Identifier" &&
        storeFactoryLocals.has(callee.callee.name)
      ) {
        return node.arguments.length > 0;
      }
      return false;
    }

    return {
      ImportDeclaration(node) {
        if (!ZUSTAND_SOURCES.has(node.source.value)) return;
        for (const spec of node.specifiers) {
          if (
            spec.type === "ImportSpecifier" &&
            spec.imported.type === "Identifier" &&
            STORE_FACTORIES.has(spec.imported.name)
          ) {
            storeFactoryLocals.add(spec.local.name);
          }
        }
      },
      CallExpression(node) {
        if (isStoreCreatorCall(node)) {
          zustandStoreDepth += 1;
          return;
        }
        if (
          zustandStoreDepth > 0 &&
          node.callee.type === "MemberExpression" &&
          !node.callee.computed &&
          node.callee.object.type === "Identifier" &&
          node.callee.object.name === "api"
        ) {
          context.report({ node, messageId: "noApiInStore" });
        }
      },
      "CallExpression:exit"(node) {
        if (isStoreCreatorCall(node)) {
          zustandStoreDepth -= 1;
        }
      },
    };
  },
};

export default {
  rules: {
    "no-api-in-zustand-store": noApiInZustandStoreRule,
  },
};

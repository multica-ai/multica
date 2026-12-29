import reactConfig from "@multica/eslint-config/react";
import { ICON_LIBRARY_IMPORT_PATTERNS, REDUCED_MOTION_IMPORT } from "@multica/eslint-config/base";
import { NO_ROUND_CONTROLS } from "@multica/eslint-config/control-shape";
import { NO_RAW_CHECKBOX } from "@multica/eslint-config/raw-checkbox";
import { NO_FULL_PAGE_NAVIGATION } from "@multica/eslint-config/full-page-navigation";
import { NO_SYSTEM_ONLY_REDUCED_MOTION } from "@multica/eslint-config/reduced-motion";
import { NO_TRANSITION_END_OVERFLOW } from "@multica/eslint-config/transition-end-overflow";
import i18next from "eslint-plugin-i18next";
import {
  NO_IMPLICIT_LOCALE,
  NO_UNTRANSLATED_ATTRIBUTES,
  NO_UNTRANSLATED_TOAST,
} from "./eslint-i18n-guard.mjs";

// Global i18n protection. Every JSX text node in this package must pass
// through useT() — raw strings become a build error. Scope of
// `mode: "jsx-text-only"`: flags raw strings inside JSX children only;
// attribute values and plain TS literals are allowed through — the two doors
// `eslint-i18n-guard.mjs` pins shut.

// Package boundary: views consumes stores but never defines them, and stays
// router-agnostic across both source and tests (use NavigationAdapter,
// useNavigation(), and <AppLink>).
const STORE_FACTORY_MESSAGE =
  "packages/views must not define stores. Define the store in packages/core and import it here.";
const STORE_FACTORY_IMPORTS = ["zustand", "zustand/vanilla"].map((name) => ({
  name,
  importNames: ["create", "createStore"],
  message: STORE_FACTORY_MESSAGE,
}));
const ROUTER_IMPORT_PATTERNS = [
  {
    regex: "^(next|react-router-dom)(/.*)?$",
    message:
      "packages/views is shared by web and desktop: do not import next/* or react-router-dom. Use NavigationAdapter, useNavigation(), and <AppLink>.",
  },
];
const NO_ROUTER_MOCK = {
  selector:
    "CallExpression[callee.object.name='vi'][callee.property.name='mock'] > Literal[value=/^(next(\\/.*)?|react-router-dom)$/]",
  message:
    "Views tests must not mock next/* or react-router-dom. Provide a NavigationAdapter test wrapper instead.",
};

export default [
  ...reactConfig,
  {
    files: ["**/*.tsx"],
    ignores: ["**/*.test.tsx", "test/**"],
    plugins: { i18next },
    rules: {
      "i18next/no-literal-string": [
        "error",
        { mode: "jsx-text-only" },
      ],
    },
  },
  {
    // Toasts are fired from hooks (`.ts`) as often as from components.
    files: ["**/*.{ts,tsx}"],
    ignores: ["**/*.test.{ts,tsx}", "test/**"],
    rules: {
      "no-restricted-syntax": [
        "error",
        NO_UNTRANSLATED_ATTRIBUTES,
        NO_UNTRANSLATED_TOAST,
        NO_IMPLICIT_LOCALE,
        NO_ROUND_CONTROLS,
        NO_RAW_CHECKBOX,
        NO_FULL_PAGE_NAVIGATION,
        NO_SYSTEM_ONLY_REDUCED_MOTION,
        NO_TRANSITION_END_OVERFLOW,
      ],
      "no-restricted-imports": [
        "error",
        {
          paths: [...STORE_FACTORY_IMPORTS, REDUCED_MOTION_IMPORT],
          patterns: [...ICON_LIBRARY_IMPORT_PATTERNS, ...ROUTER_IMPORT_PATTERNS],
        },
      ],
    },
  },
  {
    files: ["**/*.test.{ts,tsx}", "test/**/*.{ts,tsx}"],
    rules: {
      "no-restricted-imports": [
        "error",
        {
          paths: [REDUCED_MOTION_IMPORT],
          patterns: [...ICON_LIBRARY_IMPORT_PATTERNS, ...ROUTER_IMPORT_PATTERNS],
        },
      ],
      "no-restricted-syntax": ["error", NO_ROUTER_MOCK],
    },
  },
  {
    // The dev toolbar only exists in development builds and speaks to the
    // people building Multica, so its copy is not translated. Features declare
    // their toolbar actions in a `dev-actions.ts` beside their own code.
    files: ["dev-toolbar/**/*.{ts,tsx}", "**/dev-actions.ts"],
    ignores: ["**/*.test.{ts,tsx}", "test/**"],
    rules: {
      "i18next/no-literal-string": "off",
      "no-restricted-syntax": ["error", NO_ROUND_CONTROLS, NO_RAW_CHECKBOX, NO_FULL_PAGE_NAVIGATION, NO_SYSTEM_ONLY_REDUCED_MOTION, NO_TRANSITION_END_OVERFLOW],
    },
  },
];

import reactConfig from "@multica/eslint-config/react";
import { ICON_LIBRARY_IMPORT_PATTERNS, REDUCED_MOTION_IMPORT } from "@multica/eslint-config/base";
import { NO_ROUND_CONTROLS } from "@multica/eslint-config/control-shape";
import { NO_RAW_CHECKBOX } from "@multica/eslint-config/raw-checkbox";

// Package boundary: packages/ui owns UI primitives and shared styles only.
// No business logic, @multica/core, @multica/views, or router imports.
const UI_BOUNDARY_IMPORT_PATTERNS = [
  {
    regex: "^@multica/(core|views)(/.*)?$",
    message:
      "packages/ui must stay independent of @multica/core and @multica/views. Pass data or handlers in via props.",
  },
  {
    regex: "^(next|react-router-dom)(/.*)?$",
    message:
      "packages/ui is framework-agnostic: keep router/framework imports in apps/web or apps/desktop.",
  },
];

export default [
  ...reactConfig,
  {
    files: ["**/*.{ts,tsx}"],
    rules: {
      "no-restricted-imports": [
        "error",
        {
          paths: [REDUCED_MOTION_IMPORT],
          patterns: [...ICON_LIBRARY_IMPORT_PATTERNS, ...UI_BOUNDARY_IMPORT_PATTERNS],
        },
      ],
    },
  },
  {
    files: ["**/*.tsx"],
    ignores: ["**/*.test.tsx"],
    rules: {
      "no-restricted-syntax": ["error", NO_ROUND_CONTROLS, NO_RAW_CHECKBOX],
    },
  },
  {
    files: ["icons/drawings/*.mjs"],
    languageOptions: {
      globals: { process: "readonly", console: "readonly", URL: "readonly" },
    },
  },
];

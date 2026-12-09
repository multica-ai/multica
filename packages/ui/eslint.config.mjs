import reactConfig from "@multica/eslint-config/react";
import { NO_ROUND_CONTROLS } from "@multica/eslint-config/control-shape";
import { NO_RAW_CHECKBOX } from "@multica/eslint-config/raw-checkbox";

export default [
  ...reactConfig,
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

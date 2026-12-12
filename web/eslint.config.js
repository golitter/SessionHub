import parser from "@babel/eslint-parser"
import js from "@eslint/js"
import hooks from "eslint-plugin-react-hooks"
import refresh from "eslint-plugin-react-refresh"
import globals from "globals"

export default [
  {
    files: ["**/*.{ts,tsx}"],
    languageOptions: {
      parser,
      parserOptions: {
        requireConfigFile: false,
        babelOptions: { parserOpts: { plugins: ["typescript", "jsx"] } },
      },
      globals: { ...globals.browser, ...globals.node },
    },
    plugins: { "react-hooks": hooks, "react-refresh": refresh },
    rules: {
      ...js.configs.recommended.rules,
      // tsc checks names and unused declarations, including type-only imports.
      "no-undef": "off",
      "no-unused-vars": "off",
      "no-redeclare": "off",
      "react-hooks/rules-of-hooks": "error",
      "react-hooks/exhaustive-deps": "error",
      "react-refresh/only-export-components": ["error", { allowConstantExport: true }],
    },
  },
]

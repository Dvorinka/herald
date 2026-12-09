import { defineConfig } from "oxlint";

export default defineConfig({
  plugins: ["typescript", "react", "react-hooks", "jsx-a11y", "import", "unicorn", "oxc"],
  ignorePatterns: ["tools/oxlint/anti-slop/**", "src/api/schema.d.ts", "dist/**", "node_modules/**", "test-results/**", "playwright-report/**"],
  jsPlugins: [{ name: "anti-slop", specifier: "./tools/oxlint/anti-slop/index.ts" }],
  categories: { correctness: "error", suspicious: "warn" },
  overrides: [
    // shadcn primitives forward htmlFor and children from the call site.
    { files: ["src/components/ui/**"], rules: { "jsx-a11y/label-has-associated-control": "off" } },
  ],
  rules: {
    "anti-slop/no-chained-type-assertions": "error",
    "anti-slop/no-widen-then-assert": "error",
    "anti-slop/no-unsafe-dictionary-type": "error",
    "anti-slop/require-safety-comment-for-type-assertion": "error",
    "anti-slop/no-known-value-widening": "error",
    "react-hooks/rules-of-hooks": "error",
    "react-hooks/exhaustive-deps": "warn",
    "no-console": "error",
    // React 19 JSX transform; CSS and module-augmentation imports are side effects by design.
    "react/react-in-jsx-scope": "off",
    "import/no-unassigned-import": "off",
    // role="img" wraps composite devices (gauge, seal, strips) that <img> cannot contain;
    // role="group" on chip rows avoids fieldset's default box.
    "jsx-a11y/prefer-tag-over-role": "off",
    // Misfires on table cells whose child component carries its own aria-label.
    "jsx-a11y/control-has-associated-label": "off",
  },
});

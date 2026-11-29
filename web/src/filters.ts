// Kinds of files a reviewer may hide to cut clutter: tests, docs, config and
// generated files. A pure function of the path (no imports), so it can be
// bundled on its own and checked with a table test (web/e2e/filters_test.go).
// Everything else is code, which is never hidden.

export type Category = "tests" | "docs" | "config" | "generated";

/** In the order the filter lists them. */
export const CATEGORIES: Category[] = ["tests", "docs", "config", "generated"];

export const CATEGORY_LABEL: Record<Category, string> = {
  tests: "Tests",
  docs: "Docs",
  config: "Config",
  generated: "Generated and lock files",
};

const GENERATED_NAMES = new Set(["go.sum", "package-lock.json", "npm-shrinkwrap.json", "pnpm-lock.yaml", "yarn.lock", "cargo.lock", "poetry.lock", "bun.lockb"]);
const GENERATED_DIRS = new Set(["vendor", "node_modules", "dist", "__snapshots__"]);
const GENERATED_RE = /(\.lock|\.pb\.go|_pb2\.py|\.min\.js|\.min\.css|\.snap)$|_generated\.|\.generated\.|\.gen\./;

const TEST_DIRS = new Set(["test", "tests", "__tests__", "testdata", "spec", "e2e"]);
const TEST_RE = /(_test\.go|_test\.py|_spec\.rb)$|^test_.*\.py$|\.(test|spec)\.[^.]+/;

const DOC_RE = /\.(md|mdx|markdown|rst|adoc)$/;
const DOC_NAMES = /^(changelog|license|licence|notice|copying)([-_][a-z0-9]+)*(\.(md|txt|rst))?$/;

const CONFIG_RE = /\.(ya?ml|toml|ini|cfg|conf)$/;
const CONFIG_NAMES = new Set([
  ".editorconfig",
  ".gitignore",
  ".gitattributes",
  ".dockerignore",
  ".npmrc",
  ".nvmrc",
  ".prettierignore",
  ".eslintignore",
  ".babelrc",
  "renovate.json",
  ".renovaterc",
  ".renovaterc.json",
  "biome.json",
  "deno.json",
  "jsconfig.json",
  "vercel.json",
  "devcontainer.json",
]);
// Tool config files that may be JSON or JS: tsconfig.base.json, .eslintrc.json, .prettierrc.
const CONFIG_JSON_RE = /^(tsconfig|jsconfig)(\.[\w-]+)?\.json$|^\.(eslintrc|prettierrc|stylelintrc|babelrc|swcrc)(\.json)?$/;
const CONFIG_DIRS = new Set([".github", ".devcontainer", ".vscode", ".circleci"]);

/** The category a changed file belongs to, or null for code. Generated wins
 * over the others (pnpm-lock.yaml is generated, not config), then tests, docs
 * and config. */
export function categorize(path: string): Category | null {
  const parts = path.split("/");
  const name = parts[parts.length - 1];
  const lower = name.toLowerCase();
  const dirs = parts.slice(0, -1);

  if (GENERATED_NAMES.has(lower) || GENERATED_RE.test(lower) || dirs.some((d) => GENERATED_DIRS.has(d))) return "generated";
  if (TEST_RE.test(lower) || dirs.some((d) => TEST_DIRS.has(d))) return "tests";
  if (DOC_RE.test(lower) || DOC_NAMES.test(lower) || dirs[0] === "docs" || (lower.endsWith(".txt") && dirs.some((d) => d === "docs" || d === "doc"))) return "docs";
  if (
    CONFIG_RE.test(lower) ||
    CONFIG_NAMES.has(lower) ||
    CONFIG_JSON_RE.test(lower) ||
    lower.startsWith("dockerfile") ||
    lower.endsWith(".dockerfile") ||
    CONFIG_DIRS.has(dirs[0])
  )
    return "config";
  return null;
}

/** A stored list of categories, keeping only known ones (null if it isn't a list). */
export function parseCategories(v: unknown): Category[] | null {
  if (!Array.isArray(v)) return null;
  return CATEGORIES.filter((c) => v.includes(c));
}

// Kinds of files a reviewer may hide to cut clutter: tests, docs, config and
// generated files. A pure function of the path (no imports), so it can be
// bundled on its own and checked with a table test (web/e2e/filters_test.go).
//
// Hiding is for clutter, never for what changes behaviour or who controls the
// repo, so some files are always shown (NEVER below): agent instructions, CI,
// CODEOWNERS, licences, dependency manifests, deploy files, API contracts and
// translations. Folder rules look at the file type: source code under spec/,
// e2e/, docs/, dist/ or a nested vendor/ stays visible unless its own name
// says it's a test or generated. Everything else is code, never hidden.

export type Category = "tests" | "docs" | "config" | "generated";

/** In the order the filter lists them. */
export const CATEGORIES: Category[] = ["tests", "docs", "config", "generated"];

export const CATEGORY_LABEL: Record<Category, string> = {
  tests: "Tests",
  docs: "Docs",
  config: "Editor and lint config",
  generated: "Generated and lock files",
};

/** What each kind covers, shown in the filter. */
export const CATEGORY_HINT: Record<Category, string> = {
  tests: "*_test.go, *.test.ts, test_*.py; test/, tests/, testdata/ folders",
  docs: "Markdown and reST, changelogs, pages and images under docs/",
  config: ".editorconfig, prettier and eslint JSON/YAML, tsconfig, golangci, .vscode settings, dependabot, renovate",
  generated: "lock files, go.sum, vendor/, node_modules/, dist/ output, *.pb.go, *.min.js",
};

/** Files that are always shown, whatever the rules below say. */
export const NEVER_HIDDEN =
  "code, agent instructions and skills (CLAUDE.md, AGENTS.md, SKILL.md, .claude/…, *.prompt.md), files that run commands on their own (VS Code tasks, dev containers, git hooks), config and build files that are code (*.config.js, conftest.py, Makefile, Rakefile, Justfile…), CI workflows, CODEOWNERS, licences, dependency manifests, Docker and deploy files, API contracts and translations";

const SOURCE_EXT = new Set(
  "go ts tsx mts cts js jsx mjs cjs py rb rs java kt kts swift c h cc cpp cxx hpp cs php sh bash zsh fish ps1 scala clj ex exs erl hs ml fs lua pl r dart vue svelte sql m mm zig nim groovy".split(" "),
);
const ext = (name: string) => (name.includes(".") ? name.slice(name.lastIndexOf(".") + 1) : "");

/** Whether a path is source code (built or run), by its extension. */
export const isCodeFile = (path: string) => SOURCE_EXT.has(ext(path.slice(path.lastIndexOf("/") + 1).toLowerCase()));

// ---------------------------------------------------------------- never hidden

const AGENT_NAMES = new Set(["claude.md", "claude.local.md", "agents.md", "gemini.md", "skill.md", ".cursorrules", ".windsurfrules", "copilot-instructions.md"]);
const AGENT_DIRS = new Set([".claude", ".cursor", ".gemini", ".codex", ".agents", ".opencode", ".windsurf", "prompts"]);
// Copilot's .github/instructions/, prompts/, agents/ and chatmodes/ files, wherever they are.
const AGENT_SUFFIX_RE = /\.(instructions|prompt|agent|chatmode)\.md$/;
// Skills, slash commands and agent definitions: their Markdown, at any depth (code there follows the usual rules).
const AGENT_MD_DIRS = new Set(["skills", "commands", "agents"]);
// Files whose commands run on their own: editor tasks and launch configs, dev containers, git hooks.
const AUTORUN_NAMES = new Set(["devcontainer.json", ".devcontainer.json", ".pre-commit-config.yaml", "lefthook.yml", "lefthook.yaml", ".lefthook.yml", ".lefthook.yaml", "lefthook-local.yml"]);
// Config and build files that are code: they run when tests or builds run.
const EXEC_CONFIG_RE = /\.config\.[cm]?[jt]s$|^\.[\w-]+rc\.[cm]?[jt]s$|\.(mk|bzl|cmake)$|^(build|settings)\.gradle(\.kts)?$/;
const EXEC_NAMES = new Set([
  "conftest.py",
  "rakefile",
  "gemfile",
  "makefile",
  "gnumakefile",
  "setup.py",
  "noxfile.py",
  "tasks.py",
  "fabfile.py",
  "justfile",
  ".justfile",
  "taskfile.yml",
  "taskfile.yaml",
  "taskfile.dist.yml",
  "magefile.go",
  "earthfile",
  "build",
  "build.bazel",
  "workspace",
  "workspace.bazel",
  "module.bazel",
  "cmakelists.txt",
  "meson.build",
  "build.sbt",
  "build.zig",
  "build.rs",
  "vagrantfile",
  "gulpfile.js",
  "gruntfile.js",
  "dangerfile.js",
  "dangerfile.ts",
]);
const CI_NAMES = new Set([".gitlab-ci.yml", ".gitlab-ci.yaml", ".travis.yml", "azure-pipelines.yml", "bitbucket-pipelines.yml", "jenkinsfile", "cloudbuild.yaml", "cloudbuild.yml"]);
const LICENSE_RE = /^(license|licence|notice|copying|unlicense)([-_.][\w.-]*)?$/;
const MANIFEST_NAMES = new Set([
  "package.json",
  "go.mod",
  "go.work",
  "cargo.toml",
  "pyproject.toml",
  "setup.py",
  "setup.cfg",
  "pipfile",
  "gemfile",
  "pom.xml",
  "composer.json",
  "mix.exs",
  "deno.json",
  "deno.jsonc",
  "pubspec.yaml",
  "package.swift",
]);
const MANIFEST_RE = /^requirements[\w.-]*\.(txt|in)$|^(build|settings)\.gradle(\.kts)?$|\.(csproj|fsproj|vbproj|gemspec|cabal)$/;
const INFRA_DIRS = new Set(["k8s", "kubernetes", "kustomize", "helm", "charts", "deploy", "deployment", "deployments", "terraform", "infra", "ansible", "nginx", "apache", "httpd"]);
const INFRA_RE = /^dockerfile|\.dockerfile$|^(docker-)?compose[\w.-]*\.ya?ml$|\.(tf|tfvars|hcl)$|^(nginx|apache|apache2|httpd)[\w.-]*\.conf$|^procfile$|^fly\.toml$|^vercel\.json$|^netlify\.toml$|^app\.ya?ml$/;
const CONTRACT_RE = /^(openapi|swagger|asyncapi)[\w.-]*\.(ya?ml|json)$|\.(proto|graphql|gql|avsc)$/;
const LOCALE_DIRS = new Set(["locales", "locale", "i18n", "l10n", "lang", "langs", "translations"]);
const LOCALE_RE = /\.(po|pot|mo|xliff|xlf|strings|stringsdict|arb|resx)$|^strings\.xml$|^messages[\w-]*\.properties$/;

function neverHidden(name: string, dirs: string[], source: boolean): boolean {
  return (
    AGENT_NAMES.has(name) ||
    dirs.some((d) => AGENT_DIRS.has(d)) ||
    AGENT_SUFFIX_RE.test(name) ||
    ((name.endsWith(".md") || name.endsWith(".mdc")) && dirs.some((d) => AGENT_MD_DIRS.has(d))) ||
    AUTORUN_NAMES.has(name) ||
    EXEC_NAMES.has(name) ||
    EXEC_CONFIG_RE.test(name) ||
    (dirs[0] === ".vscode" && (name === "tasks.json" || name === "launch.json")) ||
    dirs[0] === ".husky" ||
    (dirs[0] === ".github" && dirs[1] === "workflows") ||
    dirs[0] === ".circleci" ||
    dirs[0] === ".buildkite" ||
    CI_NAMES.has(name) ||
    name === "codeowners" ||
    LICENSE_RE.test(name) ||
    MANIFEST_NAMES.has(name) ||
    MANIFEST_RE.test(name) ||
    INFRA_RE.test(name) ||
    CONTRACT_RE.test(name) ||
    LOCALE_RE.test(name) ||
    // Manifests, values and strings in those folders (code there follows the usual rules).
    (!source && dirs.some((d) => INFRA_DIRS.has(d) || LOCALE_DIRS.has(d)))
  );
}

// ---------------------------------------------------------------- the kinds

const LOCK_NAMES = new Set(["go.sum", "package-lock.json", "npm-shrinkwrap.json", "pnpm-lock.yaml", "yarn.lock", "bun.lockb", "bun.lock", "gemfile.lock", "cargo.lock", "poetry.lock"]);
const GENERATED_NAME_RE = /\.lock$|\.pb\.go$|\.pb\.gw\.go$|_pb2(_grpc)?\.pyi?$|\.min\.(js|css)$|\.snap$|\.(js|css)\.map$|_generated\.|\.generated\.|\.gen\.|^zz_generated/;
// In dist/: the build's output. JavaScript and CSS there are bundles; other
// source code (a Go package named dist) is code.
const DIST_OUTPUT = new Set(["js", "mjs", "cjs", "css", "map"]);

const CODE_TEST_EXT = "(?:js|jsx|ts|tsx|mjs|cjs|mts|cts|vue|svelte|py|rb|go|rs|java|kt|swift|cs|php|dart)";
const TEST_NAME_RE = new RegExp(`(_test\\.go|_test\\.py|_spec\\.rb|_test\\.rb|_test\\.exs|Test\\.java|Tests?\\.(kt|swift|cs))$|^test_.*\\.py$|\\.(test|spec)\\.${CODE_TEST_EXT}$`);
/** Folders whose every file is a test (code or fixture). */
const TEST_DIRS = new Set(["test", "tests", "__tests__", "testdata", "__mocks__"]);

const DOC_EXT = new Set(["md", "mdx", "markdown", "rst", "adoc", "txt"]);
const DOCS_DIR_EXT = new Set([...DOC_EXT, "png", "jpg", "jpeg", "gif", "svg", "webp", "pdf", "drawio", "excalidraw"]);
const DOC_NAME_RE = /^(changelog|changes|history|news|authors|contributors)([-_][a-z0-9]+)*(\.(md|txt|rst|adoc))?$/;

const CONFIG_NAMES = new Set([
  ".editorconfig",
  ".gitignore",
  ".gitattributes",
  ".prettierignore",
  ".eslintignore",
  ".stylelintignore",
  ".golangci.yml",
  ".golangci.yaml",
  ".golangci.toml",
  "renovate.json",
  "renovate.json5",
  ".markdownlint.json",
  ".markdownlint.yaml",
  ".markdownlint.yml",
  ".markdownlintignore",
  ".yamllint",
  ".yamllint.yml",
  ".yamllint.yaml",
  "biome.json",
  "biome.jsonc",
  ".clang-format",
  ".clang-tidy",
  ".rubocop.yml",
  "rustfmt.toml",
  ".rustfmt.toml",
  "clippy.toml",
  ".flake8",
  ".pylintrc",
  "ruff.toml",
  ".ruff.toml",
  ".isort.cfg",
  ".swiftlint.yml",
  ".codespellrc",
  "_typos.toml",
  ".typos.toml",
  "cspell.json",
  ".cspell.json",
]);
const CONFIG_RE = /^\.(prettierrc|eslintrc|stylelintrc|commitlintrc|lintstagedrc|renovaterc)([\w.-]*)$|^(tsconfig|jsconfig)([\w.-]*)\.json$|^(eslint|prettier|stylelint|commitlint)\.config\.\w+$/;
const CONFIG_DIRS = new Set([".vscode", ".devcontainer", ".idea", ".fleet", ".zed"]);

/** The kind a changed file belongs to, or null for code (never hidden).
 * Generated wins over the others (pnpm-lock.yaml is generated), then tests,
 * config and docs. */
export function categorize(path: string): Category | null {
  const parts = path.split("/");
  const name = parts[parts.length - 1].toLowerCase();
  const dirs = parts.slice(0, -1);
  const e = ext(name);
  const source = SOURCE_EXT.has(e);

  // Vendored dependencies (Go's root vendor/) and installed packages.
  if (dirs[0] === "vendor" || dirs.includes("node_modules")) return "generated";
  if (neverHidden(name, dirs, source)) return null;

  if (LOCK_NAMES.has(name) || GENERATED_NAME_RE.test(name) || dirs.includes("__snapshots__")) return "generated";
  if (dirs.includes("dist") && (!source || DIST_OUTPUT.has(e) || name.endsWith(".d.ts"))) return "generated";
  // A nested vendor/ (copied packages): its non-code files; code there stays visible.
  if (dirs.includes("vendor") && !source) return "generated";

  if (TEST_NAME_RE.test(parts[parts.length - 1]) || TEST_NAME_RE.test(name)) return "tests";
  if (dirs.some((d) => TEST_DIRS.has(d))) return "tests";
  // e2e/ holds test code and fixtures; code there is a test only if its name says so (above).
  if (dirs.includes("e2e") && !source) return "tests";
  // spec/ is RSpec's folder: Ruby files only.
  if (dirs.includes("spec") && e === "rb") return "tests";

  if (CONFIG_NAMES.has(name) || CONFIG_RE.test(name) || CONFIG_DIRS.has(dirs[0])) return "config";
  if (dirs[0] === ".github" && (dirs[1] === "ISSUE_TEMPLATE" || dirs[1] === "DISCUSSION_TEMPLATE")) return "config";
  if (path === ".github/dependabot.yml" || path === ".github/dependabot.yaml") return "config";

  if (DOC_EXT.has(e) && e !== "txt") return "docs";
  if (DOC_NAME_RE.test(name)) return "docs";
  if ((dirs.includes("docs") || dirs.includes("doc")) && DOCS_DIR_EXT.has(e)) return "docs";
  return null;
}

/** A stored list of categories, keeping only known ones (null if it isn't a list). */
export function parseCategories(v: unknown): Category[] | null {
  if (!Array.isArray(v)) return null;
  return CATEGORIES.filter((c) => v.includes(c));
}

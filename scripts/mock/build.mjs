#!/usr/bin/env node
/**
 * Builds a React + Tailwind v4 + @multica/ui interactive mockup entry into a
 * single, self-contained, offline HTML file suitable for uploading as a Multica
 * attachment and previewing inside the sandboxed HTML viewer (`sandbox="allow-scripts"`).
 *
 * The entry file can live outside the repository (e.g. `../mock/app.tsx`) so
 * design prototypes never dirty the checkout or require a PR.
 *
 * Usage:
 *   pnpm mock:build <entry.tsx> --out <output.html> [--title "..."] [--lang zh-CN] [--strict-size]
 */

import { existsSync, mkdirSync, mkdtempSync, readdirSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { createRequire } from "node:module";
import { dirname, join, resolve } from "node:path";
import { pathToFileURL } from "node:url";

export const repoRoot = resolve(import.meta.dirname, "../..");

/** Multica's default server-side HTML attachment text-preview limit (2 MiB). */
export const PREVIEW_LIMIT_BYTES = 2 * 1024 * 1024;

export function parseBuildArgs(argv) {
  const args = {
    entry: null,
    out: null,
    title: "Multica Interactive Mockup",
    lang: "zh-CN",
    strictSize: false,
  };
  for (let i = 0; i < argv.length; i += 1) {
    const token = argv[i];
    if (token === "--out" || token === "-o") args.out = argv[++i] ?? null;
    else if (token === "--title") args.title = argv[++i] ?? args.title;
    else if (token === "--lang") args.lang = argv[++i] ?? args.lang;
    else if (token === "--strict-size") args.strictSize = true;
    else if (!token.startsWith("-") && !args.entry) args.entry = token;
    else throw new Error(`Unknown or unexpected argument: ${token}`);
  }
  return args;
}

export function escapeHtmlText(text) {
  return String(text)
    .replace(/&/g, "&amp;")
    .replace(/</g, "&lt;")
    .replace(/>/g, "&gt;")
    .replace(/"/g, "&quot;");
}

/**
 * Assembles one self-contained HTML document from compiled CSS and IIFE JS.
 * Escapes closing tags inside inline `<style>` / `<script>` payloads so bundle
 * string literals can never break out of their element.
 */
export function assembleSingleFileHtml({ title, lang, css, js }) {
  const safeCss = css.replace(/<\//g, "<\\/");
  const safeJs = js.replace(/<\/script/gi, "<\\/script").replace(/<!--/g, "<\\!--");
  return [
    "<!doctype html>",
    `<html lang="${escapeHtmlText(lang)}">`,
    "<head>",
    '<meta charset="utf-8">',
    '<meta name="viewport" content="width=device-width,initial-scale=1,viewport-fit=cover">',
    `<title>${escapeHtmlText(title)}</title>`,
    `<style>${safeCss}</style>`,
    "</head>",
    "<body>",
    '<div id="mock-root"></div>',
    `<script>${safeJs}</script>`,
    "</body>",
    "</html>",
  ].join("");
}

function toPosixPath(filePath) {
  return filePath.replace(/\\/g, "/");
}

function buildEntryStylesheet(entryDir) {
  const uiDir = toPosixPath(join(repoRoot, "packages/ui"));
  const mockShellDir = toPosixPath(join(repoRoot, "apps/storybook/src"));
  const sourceDir = toPosixPath(entryDir);
  return [
    '@import "tailwindcss";',
    '@import "tw-animate-css";',
    '@import "shadcn/tailwind.css";',
    `@import ${JSON.stringify(`${uiDir}/styles/tokens.css`)};`,
    `@import ${JSON.stringify(`${uiDir}/styles/theme-variables.css`)};`,
    `@import ${JSON.stringify(`${uiDir}/styles/appearance.css`)};`,
    `@import ${JSON.stringify(`${uiDir}/styles/base.css`)};`,
    "",
    "@custom-variant dark (&:is(.dark *));",
    "",
    ":root {",
    '  --font-sans: "Inter", var(--font-cjk-sans);',
    '  --font-cjk-sans: -apple-system, BlinkMacSystemFont, "Segoe UI", "PingFang SC",',
    '                   "Microsoft YaHei", "Noto Sans CJK SC", "Apple SD Gothic Neo",',
    '                   "Malgun Gothic", "Noto Sans CJK KR", sans-serif;',
    "  --font-mono: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace;",
    "}",
    "",
    "html, body {",
    "  margin: 0;",
    "  min-height: 100%;",
    "  background: var(--page-canvas);",
    "  color: var(--foreground);",
    "}",
    "",
    `@source "${uiDir}/**/*.tsx";`,
    `@source "${mockShellDir}/mock-shell.tsx";`,
    `@source "${sourceDir}/**/*.{tsx,ts,jsx,js,html}";`,
    "",
  ].join("\n");
}

function buildBootstrapSource(entryFile) {
  const entryImport = JSON.stringify(toPosixPath(entryFile));
  return [
    'import "./mock-entry.css";',
    'import { createElement } from "react";',
    'import { createRoot } from "react-dom/client";',
    'import { TooltipProvider } from "@multica/ui/components/ui/tooltip";',
    `import * as Entry from ${entryImport};`,
    "",
    'const params = new URLSearchParams(window.location.search);',
    'const urlTheme = params.get("theme");',
    'if (urlTheme === "dark") {',
    '  document.documentElement.classList.add("dark", "theme-dark");',
    '} else if (urlTheme === "light") {',
    '  document.documentElement.classList.remove("dark", "theme-dark");',
    '  document.documentElement.classList.add("theme-light");',
    "}",
    "",
    'const container = document.getElementById("mock-root");',
    'if (!container) throw new Error("Missing #mock-root container");',
    'if (typeof Entry.mount === "function") {',
    "  Entry.mount(container);",
    '} else if (typeof Entry.default === "function") {',
    "  createRoot(container).render(",
    "    createElement(TooltipProvider, null, createElement(Entry.default)),",
    "  );",
    "} else {",
    '  throw new Error("Mock entry must export a default React component or a mount(el) function.");',
    "}",
    "",
  ].join("\n");
}

async function loadStorybookTool(specifier) {
  const storybookRequire = createRequire(join(repoRoot, "apps/storybook/package.json"));
  const resolved = storybookRequire.resolve(specifier);
  return import(pathToFileURL(resolved).href);
}

/**
 * Compiles `entry` into a single offline HTML file at `out`.
 * Returns `{ out, bytes, cssBytes, jsBytes, withinPreviewLimit }`.
 */
export async function buildMock({
  entry,
  out,
  title = "Multica Interactive Mockup",
  lang = "zh-CN",
  strictSize = false,
}) {
  const entryAbs = resolve(entry);
  if (!existsSync(entryAbs)) {
    throw new Error(`Mock entry file not found: ${entryAbs}`);
  }
  const outAbs = resolve(out);
  const entryDir = dirname(entryAbs);

  const cacheBase = join(repoRoot, "apps/storybook/node_modules/.cache");
  mkdirSync(cacheBase, { recursive: true });
  const workDir = mkdtempSync(join(cacheBase, "multica-mock-build-"));
  const distDir = join(workDir, "dist");
  try {
    const storybookRequire = createRequire(join(repoRoot, "apps/storybook/package.json"));
    const uiRequire = createRequire(join(repoRoot, "packages/ui/package.json"));

    writeFileSync(join(workDir, "mock-entry.css"), buildEntryStylesheet(entryDir), "utf8");
    const bootstrapPath = join(workDir, "mock-bootstrap.tsx");
    writeFileSync(bootstrapPath, buildBootstrapSource(entryAbs), "utf8");

    const [{ build }, reactPluginMod, tailwindPluginMod] = await Promise.all([
      loadStorybookTool("vite"),
      loadStorybookTool("@vitejs/plugin-react"),
      loadStorybookTool("@tailwindcss/vite"),
    ]);
    const reactPlugin = reactPluginMod.default ?? reactPluginMod;
    const tailwindPlugin = tailwindPluginMod.default ?? tailwindPluginMod;

    // Allow external entry files outside the repo to import workspace packages
    // (`motion/react`, `sonner`, `@base-ui/react`, `react`, etc.) without
    // having their own node_modules.
    const resolveWorkspaceDeps = {
      name: "multica-mock-resolve-workspace-deps",
      resolveId(source, importer) {
        if (!importer || source.startsWith(".") || source.startsWith("/") || source.startsWith("\0")) {
          return null;
        }
        if (source.startsWith("@multica/")) return null;
        for (const req of [storybookRequire, uiRequire]) {
          try {
            return req.resolve(source);
          } catch {
            // Try next workspace resolver.
          }
        }
        return null;
      },
    };

    const resolveFromStorybook = (pkg) => dirname(storybookRequire.resolve(`${pkg}/package.json`));

    await build({
      root: join(repoRoot, "apps/storybook"),
      configFile: false,
      logLevel: "error",
      base: "./",
      plugins: [resolveWorkspaceDeps, reactPlugin(), tailwindPlugin()],
      define: {
        "process.env.NODE_ENV": '"production"',
      },
      resolve: {
        dedupe: ["react", "react-dom"],
        alias: [
          {
            find: "@multica/mock-shell",
            replacement: join(repoRoot, "apps/storybook/src/mock-shell.tsx"),
          },
          {
            find: /^@multica\/ui\/(.+)$/,
            replacement: `${toPosixPath(join(repoRoot, "packages/ui"))}/$1`,
          },
          {
            find: "react",
            replacement: resolveFromStorybook("react"),
          },
          {
            find: "react-dom",
            replacement: resolveFromStorybook("react-dom"),
          },
        ],
      },
      build: {
        outDir: distDir,
        emptyOutDir: true,
        cssCodeSplit: false,
        sourcemap: false,
        minify: true,
        assetsInlineLimit: Number.MAX_SAFE_INTEGER,
        lib: {
          entry: bootstrapPath,
          name: "MulticaMock",
          formats: ["iife"],
          fileName: () => "mock.js",
        },
        rollupOptions: {
          output: {
            assetFileNames: (info) =>
              info.names?.some((name) => name.endsWith(".css")) ? "mock.css" : "asset-[name][extname]",
          },
        },
      },
    });

    const files = readdirSync(distDir);
    const jsFile = files.find((f) => f.endsWith(".js"));
    if (!jsFile) {
      throw new Error(`Vite build produced no JS bundle in ${distDir} (found: ${files.join(", ")})`);
    }
    const cssFiles = files.filter((f) => f.endsWith(".css")).sort();
    const js = readFileSync(join(distDir, jsFile), "utf8");
    const css = cssFiles.map((f) => readFileSync(join(distDir, f), "utf8")).join("\n");

    const html = assembleSingleFileHtml({ title, lang, css, js });
    mkdirSync(dirname(outAbs), { recursive: true });
    writeFileSync(outAbs, html, "utf8");

    const bytes = Buffer.byteLength(html, "utf8");
    const withinPreviewLimit = bytes <= PREVIEW_LIMIT_BYTES;
    if (!withinPreviewLimit && strictSize) {
      throw new Error(
        `Built HTML (${Math.ceil(bytes / 1024)} KB) exceeds Multica's ${PREVIEW_LIMIT_BYTES / 1024} KB HTML preview limit.`,
      );
    }
    return {
      out: outAbs,
      bytes,
      cssBytes: Buffer.byteLength(css, "utf8"),
      jsBytes: Buffer.byteLength(js, "utf8"),
      withinPreviewLimit,
    };
  } finally {
    rmSync(workDir, { recursive: true, force: true });
  }
}

if (import.meta.url === pathToFileURL(process.argv[1] ?? "").href) {
  try {
    const args = parseBuildArgs(process.argv.slice(2));
    if (!args.entry || !args.out) {
      console.error(
        'Usage: pnpm mock:build <entry.tsx> --out <output.html> [--title "..."] [--lang zh-CN] [--strict-size]',
      );
      process.exit(2);
    }
    const cwd = process.env.INIT_CWD ?? process.cwd();
    const result = await buildMock({
      entry: resolve(cwd, args.entry),
      out: resolve(cwd, args.out),
      title: args.title,
      lang: args.lang,
      strictSize: args.strictSize,
    });
    const kb = Math.ceil(result.bytes / 1024);
    const limitKb = PREVIEW_LIMIT_BYTES / 1024;
    const tag = result.withinPreviewLimit ? "✓" : "⚠";
    console.log(
      `${tag} Built ${result.out} (${kb} KB / ${limitKb} KB preview limit; JS ${Math.ceil(result.jsBytes / 1024)} KB, CSS ${Math.ceil(result.cssBytes / 1024)} KB)`,
    );
    if (!result.withinPreviewLimit) {
      console.warn(
        "Warning: file exceeds the default 2048 KB HTML inline preview limit; consider trimming large inline assets.",
      );
    }
  } catch (error) {
    console.error(error instanceof Error ? error.message : String(error));
    process.exit(1);
  }
}

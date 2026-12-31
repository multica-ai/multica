import { resolve } from "path";
import { defineConfig, externalizeDepsPlugin } from "electron-vite";
import react from "@vitejs/plugin-react";
import tailwindcss from "@tailwindcss/vite";

export default defineConfig({
  main: {
    plugins: [
      // `@multica/core` ships TypeScript source via `exports`; bundle it into
      // main so runtime imports such as `@multica/core/api/schema` resolve.
      externalizeDepsPlugin({ exclude: ["@multica/core"] }),
      {
        // src/main/index.ts loads main-app.ts only after taking the
        // single-instance lock, so a second instance started for a
        // multica:// link can quit without loading the app. By default
        // rolldown puts its shared runtime helpers into the main-app chunk,
        // and index.js then requires that chunk at the top — loading the
        // whole app before the lock again. Give the helpers their own chunk.
        // This is a plugin hook rather than `build.rollupOptions.output`
        // because setting `build.rollupOptions` here drops the externals that
        // electron-vite and externalizeDepsPlugin configure.
        name: "multica:split-rolldown-runtime",
        outputOptions(output) {
          const existing =
            typeof output.codeSplitting === "object" ? output.codeSplitting : {};
          return {
            ...output,
            codeSplitting: {
              ...existing,
              groups: [
                ...(existing.groups ?? []),
                { name: "rolldown-runtime", test: /rolldown[\\/]runtime/ },
              ],
            },
          };
        },
        // The split above depends on bundler internals (the runtime module id,
        // chunking rules). Fail the build if a bundler upgrade makes the entry
        // statically load main-app.ts again, instead of silently shipping the
        // slow path.
        generateBundle(_options, bundle) {
          // This hook also runs for sub-builds such as the voice worker; only
          // the bundle whose entry is src/main/index.ts is checked.
          const entry = Object.values(bundle).find(
            (file) =>
              file.type === "chunk" &&
              file.isEntry &&
              /src[\\/]main[\\/]index\.ts$/.test(file.facadeModuleId ?? ""),
          );
          if (!entry || entry.type !== "chunk") return;
          const seen = new Set<string>();
          const pending = [...entry.imports];
          while (pending.length > 0) {
            const fileName = pending.pop()!;
            if (seen.has(fileName)) continue;
            seen.add(fileName);
            const chunk = bundle[fileName];
            if (!chunk || chunk.type !== "chunk") continue;
            if (chunk.moduleIds.some((id) => /src[\\/]main[\\/]main-app\.ts$/.test(id))) {
              this.error(
                `multica:split-rolldown-runtime: ${entry.fileName} statically loads ${fileName}, ` +
                  "which contains src/main/main-app.ts. The main app must load only after " +
                  "the single-instance lock (see src/main/index.ts).",
              );
            }
            pending.push(...chunk.imports);
          }
        },
      },
    ],
  },
  preload: {
    // `@electron-toolkit/preload` must be bundled INTO the preload script:
    // the renderer windows run with `sandbox: true`, and a sandboxed preload's
    // `require` can only load `electron` plus a couple of node builtins — an
    // externalized `require("@electron-toolkit/preload")` would throw and
    // every contextBridge API would vanish. electron-vite emits preload as a
    // single CJS bundle, which is exactly what the sandbox requires.
    plugins: [externalizeDepsPlugin({ exclude: ["@electron-toolkit/preload"] })],
  },
  renderer: {
    server: {
      // Allow parallel worktrees to run `pnpm dev:desktop` side-by-side
      // (e.g. Multica Canary alongside a primary checkout) by overriding
      // the renderer port via env. Falls back to 5173 for the common case.
      port: Number(process.env.DESKTOP_RENDERER_PORT) || 5173,
      strictPort: true,
    },
    plugins: [react(), tailwindcss()],
    resolve: {
      alias: {
        "@": resolve("src/renderer/src"),
      },
      dedupe: ["react", "react-dom", "@tanstack/react-query"],
    },
  },
});

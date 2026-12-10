import { resolve } from "path";
import { defineConfig, externalizeDepsPlugin } from "electron-vite";
import react from "@vitejs/plugin-react";
import tailwindcss from "@tailwindcss/vite";

export default defineConfig({
  main: {
    plugins: [
      externalizeDepsPlugin(),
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
          return {
            ...output,
            codeSplitting: {
              groups: [{ name: "rolldown-runtime", test: /rolldown[\\/]runtime/ }],
            },
          };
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

/**
 * Config plugin: make the generated Xcode scheme's Run action build Release.
 *
 * Every `expo prebuild` regenerates `ios/` from the template, whose scheme
 * resets Run to Debug. Picking Release in Xcode's scheme editor is therefore
 * lost on the next prebuild, so the preference lives here and is re-applied
 * after the native project is written.
 */
const fs = require("node:fs");
const path = require("node:path");
const { withDangerousMod } = require("@expo/config-plugins");
const { applyReleaseRun } = require("./release-run-scheme");

function findSchemes(iosRoot) {
  if (!fs.existsSync(iosRoot)) return [];

  const files = [];
  for (const entry of fs.readdirSync(iosRoot, { withFileTypes: true })) {
    if (!entry.isDirectory() || !entry.name.endsWith(".xcodeproj")) continue;
    const schemesDir = path.join(
      iosRoot,
      entry.name,
      "xcshareddata",
      "xcschemes",
    );
    if (!fs.existsSync(schemesDir)) continue;
    for (const name of fs.readdirSync(schemesDir)) {
      if (name.endsWith(".xcscheme")) files.push(path.join(schemesDir, name));
    }
  }
  return files;
}

module.exports = function withReleaseRun(config) {
  return withDangerousMod(config, [
    "ios",
    async (withModConfig) => {
      const iosRoot = withModConfig.modRequest.platformProjectRoot;
      for (const schemePath of findSchemes(iosRoot)) {
        const before = fs.readFileSync(schemePath, "utf8");
        const after = applyReleaseRun(before);
        if (after !== before) fs.writeFileSync(schemePath, after);
      }
      return withModConfig;
    },
  ]);
};

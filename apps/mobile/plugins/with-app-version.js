/**
 * Config plugin: keep the Xcode build settings behind the General tab in step
 * with what the bundle actually carries. See xcode-version-settings.js for why
 * both views have to agree, and app.config.ts for the values' source.
 */
const fs = require("node:fs");
const path = require("node:path");
const { withDangerousMod } = require("@expo/config-plugins");
const { applyVersionSettings } = require("./xcode-version-settings");

module.exports = function withAppVersion(config) {
  return withDangerousMod(config, [
    "ios",
    async (withModConfig) => {
      const projectName = withModConfig.modRequest.projectName;
      const pbxprojPath = path.join(
        withModConfig.modRequest.platformProjectRoot,
        `${projectName}.xcodeproj`,
        "project.pbxproj",
      );
      if (!fs.existsSync(pbxprojPath)) return withModConfig;

      const before = fs.readFileSync(pbxprojPath, "utf8");
      const after = applyVersionSettings(before, {
        version: withModConfig.version,
        buildNumber: withModConfig.ios?.buildNumber ?? "1",
        displayName: withModConfig.name,
      });
      if (after !== before) fs.writeFileSync(pbxprojPath, after);
      return withModConfig;
    },
  ]);
};

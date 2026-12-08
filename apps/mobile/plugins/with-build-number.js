/**
 * Config plugin: hand out the build number (MMDD + two-digit counter) and
 * advance the counter once the native project is written.
 *
 * Deriving is the point at which a build number is consumed, so doing it here
 * keeps `expo prebuild` and `scripts/ios-run.sh` (which always prebuilds) on
 * the same rule: the project being generated carries the number that was
 * stored, and the store then holds the next one. Doing it anywhere else either
 * needs a second manual step or reuses a number when the project is derived
 * again without a build in between.
 */
const path = require("node:path");
const { withDangerousMod } = require("@expo/config-plugins");
const { advanceBuildNumber } = require(
  path.join(__dirname, "..", "scripts", "build-number.js"),
);

module.exports = function withBuildNumber(config) {
  return withDangerousMod(config, [
    "ios",
    async (withModConfig) => {
      advanceBuildNumber(withModConfig.modRequest.projectRoot);
      return withModConfig;
    },
  ]);
};

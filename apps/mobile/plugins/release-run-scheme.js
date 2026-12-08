/**
 * Rewrite the Run action's build configuration to Release in a generated
 * `.xcscheme`.
 *
 * `ios/` is generated on every prebuild (and gitignored), so a Release the
 * developer picks in Xcode's scheme editor survives only until the next
 * `expo prebuild`. Only the `LaunchAction` element is touched: Test stays on
 * Debug, Profile and Archive are Release already.
 *
 * Kept as a pure string transform so it can be tested without Xcode.
 */
const LAUNCH_ACTION_OPEN_TAG = /<LaunchAction\b[\s\S]*?>/;
const BUILD_CONFIGURATION = /buildConfiguration = "[^"]*"/;

function applyReleaseRun(schemeXml) {
  const action = schemeXml.match(LAUNCH_ACTION_OPEN_TAG);
  if (!action) return schemeXml;

  const patched = action[0].replace(
    BUILD_CONFIGURATION,
    'buildConfiguration = "Release"',
  );
  if (patched === action[0]) return schemeXml;

  return schemeXml.replace(action[0], patched);
}

module.exports = { applyReleaseRun };

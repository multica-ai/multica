/**
 * Mirrors the app version, build number and display name into the Xcode build
 * settings that the General tab edits.
 *
 * prebuild writes the real values into Info.plist (CFBundleShortVersionString,
 * CFBundleVersion, CFBundleDisplayName), but Xcode's General tab is backed by
 * MARKETING_VERSION / CURRENT_PROJECT_VERSION / INFOPLIST_KEY_CFBundleDisplayName.
 * Left alone those keep the template defaults ("1.0", "1", empty), so the
 * project looks like the version change never landed. Keep both views in sync.
 *
 * Pure string transform so it can be tested without Xcode.
 */

/** pbxproj string escaping: quote and escape backslashes/quotes. */
function quote(value) {
  return `"${String(value).replace(/\\/g, "\\\\").replace(/"/g, '\\"')}"`;
}

function setSetting(source, key, value) {
  const pattern = new RegExp(`^(\\s*)${key} = [^;]*;$`, "gm");
  return source.replace(pattern, (_match, indent) => `${indent}${key} = ${value};`);
}

/**
 * @param {string} pbxproj contents of project.pbxproj
 * @param {{ version: string, buildNumber: string, displayName: string }} values
 * @returns {string}
 */
function applyVersionSettings(pbxproj, values) {
  let next = setSetting(pbxproj, "MARKETING_VERSION", values.version);
  next = setSetting(next, "CURRENT_PROJECT_VERSION", values.buildNumber);

  if (!next.includes("INFOPLIST_KEY_CFBundleDisplayName")) {
    next = next.replace(
      /^(\s*)PRODUCT_BUNDLE_IDENTIFIER = [^;]*;$/gm,
      (_match, indent) =>
        `${indent}INFOPLIST_KEY_CFBundleDisplayName = ${quote(values.displayName)};\n${_match}`,
    );
  }

  return next;
}

module.exports = { applyVersionSettings };

const { withProjectBuildGradle } = require("expo/config-plugins");

const DEFAULT_NDK_VERSION = "28.2.13676358";

/**
 * Pins Android `ext.ndkVersion` before `apply plugin: "expo-root-project"`.
 *
 * React Native 0.86.3 ships prebuilt `libfbjni.so` compiled with NDK r28c
 * (referencing `__cxa_init_primary_exception`). Expo SDK 57's default NDK
 * (27.1.12297006) bundles an older `libc++_shared.so` that lacks this symbol,
 * causing `SoLoaderDSONotFoundError` on launch unless NDK r28c+ is used.
 */
function withAndroidNdk(config, props = {}) {
  const ndkVersion = props.ndkVersion || DEFAULT_NDK_VERSION;
  return withProjectBuildGradle(config, (modConfig) => {
    const contents = modConfig.modResults.contents;
    const anchor = 'apply plugin: "expo-root-project"';
    const block = `ext {\n  ndkVersion = "${ndkVersion}"\n}\n`;

    if (contents.includes("ndkVersion =")) {
      modConfig.modResults.contents = contents.replace(
        /ndkVersion\s*=\s*["'][^"']+["']/,
        `ndkVersion = "${ndkVersion}"`,
      );
    } else if (contents.includes(anchor)) {
      modConfig.modResults.contents = contents.replace(
        anchor,
        `${block}\n${anchor}`,
      );
    } else {
      modConfig.modResults.contents = `${block}\n${contents}`;
    }
    return modConfig;
  });
}

module.exports = withAndroidNdk;

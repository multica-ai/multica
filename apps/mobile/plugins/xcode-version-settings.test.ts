// @vitest-environment node
import { createRequire } from "node:module";
import { describe, expect, it } from "vitest";

const requireFromTest = createRequire(import.meta.url);
const { applyVersionSettings } = requireFromTest("./xcode-version-settings.js") as {
  applyVersionSettings: (
    pbxproj: string,
    values: { version: string; buildNumber: string; displayName: string },
  ) => string;
};

const buildSettings = (indent = "\t\t\t\t") =>
  [
    "/* Begin XCBuildConfiguration section */",
    "\t\tABC1 /* Debug */ = {",
    "\t\t\tisa = XCBuildConfiguration;",
    "\t\t\tbuildSettings = {",
    `${indent}ASSETCATALOG_COMPILER_APPICON_NAME = AppIcon;`,
    `${indent}CURRENT_PROJECT_VERSION = 1;`,
    `${indent}MARKETING_VERSION = 1.0;`,
    `${indent}PRODUCT_BUNDLE_IDENTIFIER = ai.letoo.mobile;`,
    `${indent}PRODUCT_NAME = Multica;`,
    "\t\t\t};",
    '\t\t\tname = Debug;',
    "\t\t};",
    "\t\tDEF2 /* Release */ = {",
    "\t\t\tisa = XCBuildConfiguration;",
    "\t\t\tbuildSettings = {",
    `${indent}CURRENT_PROJECT_VERSION = 1;`,
    `${indent}MARKETING_VERSION = "1.0";`,
    `${indent}PRODUCT_BUNDLE_IDENTIFIER = ai.letoo.mobile;`,
    `${indent}PRODUCT_NAME = Multica;`,
    "\t\t\t};",
    '\t\t\tname = Release;',
    "\t\t};",
    "/* End XCBuildConfiguration section */",
    "",
  ].join("\n");

const VERSION = "0.0.1";
const BUILD = "120801";

const flattened = (source: string) =>
  source
    .split("\n")
    .map((line) => line.trim())
    .filter(Boolean);

describe("applyVersionSettings", () => {
  it("sets the marketing version and build number on every configuration", () => {
    const next = flattened(
      applyVersionSettings(buildSettings(), {
        version: VERSION,
        buildNumber: BUILD,
        displayName: "Multica",
      }),
    );

    expect(next.filter((line) => line === `MARKETING_VERSION = ${VERSION};`)).toHaveLength(2);
    expect(
      next.filter((line) => line === `CURRENT_PROJECT_VERSION = ${BUILD};`),
    ).toHaveLength(2);
  });

  it("adds the display name the General tab reads", () => {
    const next = applyVersionSettings(buildSettings(), {
      version: VERSION,
      buildNumber: BUILD,
      displayName: "Multica (Dev)",
    });

    expect(
      next
        .split("\n")
        .filter((line) => line.includes("INFOPLIST_KEY_CFBundleDisplayName")),
    ).toEqual([
      '\t\t\t\tINFOPLIST_KEY_CFBundleDisplayName = "Multica (Dev)";',
      '\t\t\t\tINFOPLIST_KEY_CFBundleDisplayName = "Multica (Dev)";',
    ]);
  });

  it("keeps the display name out of a second run", () => {
    const values = { version: VERSION, buildNumber: BUILD, displayName: "Multica" };
    const once = applyVersionSettings(buildSettings(), values);

    expect(applyVersionSettings(once, values)).toBe(once);
  });

  it("escapes quotes in the display name", () => {
    const next = applyVersionSettings(buildSettings(), {
      version: VERSION,
      buildNumber: BUILD,
      displayName: 'Multica "Beta"',
    });

    expect(next).toContain(
      '\t\t\t\tINFOPLIST_KEY_CFBundleDisplayName = "Multica \\"Beta\\"";',
    );
  });

  it("leaves a project without those settings alone", () => {
    const podProject = '/* no build settings here */\nPRODUCT_NAME = Pods;\n';

    expect(
      applyVersionSettings(podProject, {
        version: VERSION,
        buildNumber: BUILD,
        displayName: "Multica",
      }),
    ).toBe(podProject);
  });
});

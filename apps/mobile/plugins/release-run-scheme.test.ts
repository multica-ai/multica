// @vitest-environment node
import { createRequire } from "node:module";
import { describe, expect, it } from "vitest";

const requireFromTest = createRequire(import.meta.url);
const { applyReleaseRun } = requireFromTest("./release-run-scheme.js") as {
  applyReleaseRun: (xml: string) => string;
};

const scheme = (launchConfiguration: string) => `<?xml version="1.0" encoding="UTF-8"?>
<Scheme LastUpgradeVersion = "1600">
   <BuildAction parallelizeBuildables = "YES">
      <BuildActionEntries>
         <BuildActionEntry buildForRunning = "YES">
            <BuildableReference BuildableName = "Multica.app" BlueprintName = "Multica"/>
         </BuildActionEntry>
      </BuildActionEntries>
   </BuildAction>
   <TestAction
      buildConfiguration = "Debug"
      selectedDebuggerIdentifier = "Xcode.DebuggerFoundation.Debugger.LLDB">
   </TestAction>
   <LaunchAction
      buildConfiguration = "${launchConfiguration}"
      selectedDebuggerIdentifier = "Xcode.DebuggerFoundation.Debugger.LLDB"
      selectedLauncherIdentifier = "Xcode.DebuggerFoundation.Launcher.LLDB"
      launchStyle = "0">
      <BuildableProductRunnable runnableDebuggingMode = "0">
         <BuildableReference BuildableName = "Multica.app" BlueprintName = "Multica"/>
      </BuildableProductRunnable>
   </LaunchAction>
   <ProfileAction
      buildConfiguration = "Release">
   </ProfileAction>
</Scheme>
`;

const launchConfigurationOf = (xml: string) =>
  xml.match(/<LaunchAction[\s\S]*?buildConfiguration = "([^"]*)"/)?.[1];
const testConfigurationOf = (xml: string) =>
  xml.match(/<TestAction[\s\S]*?buildConfiguration = "([^"]*)"/)?.[1];

describe("applyReleaseRun", () => {
  it("turns a Debug Run action into Release", () => {
    const patched = applyReleaseRun(scheme("Debug"));

    expect(launchConfigurationOf(patched)).toBe("Release");
  });

  it("leaves the Test action on Debug", () => {
    const patched = applyReleaseRun(scheme("Debug"));

    expect(testConfigurationOf(patched)).toBe("Debug");
  });

  it("keeps the rest of the scheme byte-identical", () => {
    const patched = applyReleaseRun(scheme("Debug"));

    expect(patched).toBe(scheme("Release"));
  });

  it("is idempotent", () => {
    const once = applyReleaseRun(scheme("Debug"));

    expect(applyReleaseRun(once)).toBe(once);
  });

  it("returns non-scheme input unchanged", () => {
    expect(applyReleaseRun("not a scheme")).toBe("not a scheme");
  });
});

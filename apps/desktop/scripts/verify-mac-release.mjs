import { execFileSync } from "node:child_process";
import { readFileSync } from "node:fs";
import { join } from "node:path";

export function verifyMacRelease(context, execute = execFileSync) {
  if (context.electronPlatformName !== "darwin") return;
  const policy = context.packager.info.options.publish;
  if (!policy || policy === "never") return;
  // afterSign runs after built-in notarization, before ZIP/DMG creation and
  // publication. Checking in the skill after upload would race CI promotion.
  const app = join(context.appOutDir, `${context.packager.appInfo.productFilename}.app`);
  let updateConfig;
  try {
    updateConfig = readFileSync(join(app, "Contents", "Resources", "app-update.yml"), "utf8");
  } catch (cause) {
    throw new Error("[verify-mac-release] packaged macOS app has no readable app-update.yml", { cause });
  }
  if (!updateConfig.trim()) {
    throw new Error("[verify-mac-release] packaged macOS app has an empty app-update.yml");
  }
  const options = { stdio: "inherit", timeout: 60_000 };
  execute("spctl", ["--assess", "--type", "execute", "--verbose", app], options);
  execute("xcrun", ["stapler", "validate", app], options);
}

export default verifyMacRelease;

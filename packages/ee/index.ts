import { registerProjectFoldersExtension } from "@multica/views/extensions";
import { projectFoldersExtension } from "./project-folders/components";

/**
 * Turns on the commercial features (packages/ee) in an app. Call once at
 * startup, before the first render.
 */
export function registerEE(): void {
  registerProjectFoldersExtension(projectFoldersExtension);
}

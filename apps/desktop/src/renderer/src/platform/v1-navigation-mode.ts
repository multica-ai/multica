// Shared flag synced by DesktopShell while the active workspace uses Multica 1.0
// (no TabBar). Lives in a leaf module so tests that stub `@/platform/navigation`
// do not need to mock it.
let desktopV1SingleTabMode = false;

export function setDesktopV1SingleTabMode(enabled: boolean): void {
  desktopV1SingleTabMode = enabled;
}

export function isDesktopV1SingleTabMode(): boolean {
  return desktopV1SingleTabMode;
}

// Element-grab contracts shared by the guest script, the main process, and the
// renderer. Kept free of Electron and React so a future browser extension can
// reuse the same payload shape and the same validation.

/** Page-level metadata captured at selection time. */
export interface GrabPageContext {
  /** URL with query string and fragment removed. */
  sanitizedUrl: string;
  title: string;
  viewportWidth: number;
  viewportHeight: number;
  scrollX: number;
  scrollY: number;
  devicePixelRatio: number;
  capturedAt: string;
}

/** Accessibility metadata for the selected element. */
export interface GrabAccessibility {
  role: string | null;
  accessibleName: string | null;
  ariaLabel: string | null;
  ariaLabelledBy: string | null;
}

/** Curated subset of computed styles — the properties an agent acts on. */
export interface GrabComputedStyles {
  display: string;
  position: string;
  width: string;
  height: string;
  margin: string;
  padding: string;
  color: string;
  backgroundColor: string;
  border: string;
  borderRadius: string;
  fontFamily: string;
  fontSize: string;
  fontWeight: string;
  lineHeight: string;
  textAlign: string;
  zIndex: string;
}

/** Rectangle in CSS pixels, either viewport- or page-relative. */
export interface GrabRect {
  x: number;
  y: number;
  width: number;
  height: number;
}

/** The selected element's extracted data. */
export interface GrabTarget {
  tagName: string;
  /** CSS selector locating the element inside the page. */
  selector: string;
  textSnippet: string;
  htmlSnippet: string;
  attributes: Record<string, string>;
  accessibility: GrabAccessibility;
  rectViewport: GrabRect;
  rectPage: GrabRect;
  computedStyles: GrabComputedStyles;
  /**
   * React component chain, root first ("<App> <Header> <Button>"). Null when
   * the page is not React or dev internals are unavailable.
   */
  reactComponents: string | null;
  /** Source file and line ("src/Button.tsx:42:3"). Null when unavailable. */
  sourceFile: string | null;
}

/** Everything captured from one click, before the screenshot is attached. */
export interface GrabPayload {
  page: GrabPageContext;
  target: GrabTarget;
  /** Text of elements around the selection, for surrounding context. */
  nearbyText: string[];
  /** Ancestor chain from the document root down to the element. */
  ancestorPath: string[];
}

/** Cropped element screenshot. Always PNG. */
export interface GrabScreenshot {
  mimeType: "image/png";
  dataUrl: string;
  width: number;
  height: number;
}

/** One unsent annotation sitting in the tray. */
export interface PageAnnotation {
  note: string;
  id: string;
  /** Issue-scoped draft key shared across desktop tabs. */
  tabId: string;
  createdAt: string;
  payload: GrabPayload;
  /** Cropped element screenshot, or null when capture failed. */
  screenshot: import("@multica/core/types").Attachment | null;
  screenshotStatus?: "uploading" | "failed";
}

/** Length budgets. Enforced in the guest script and again in the main process. */
export const GRAB_BUDGET = {
  textSnippetMaxLength: 200,
  nearbyTextEntryMaxLength: 200,
  nearbyTextMaxEntries: 10,
  htmlSnippetMaxLength: 4096,
  ancestorPathMaxEntries: 12,
  ancestorEntryMaxLength: 200,
  selectorMaxLength: 700,
  titleMaxLength: 300,
  capturedAtMaxLength: 100,
  sourceFileMaxLength: 500,
  reactComponentsMaxLength: 500,
  commentMaxLength: 2000,
  annotationsMaxPerTab: 20,
  attributeValueMaxLength: 500,
  /** Hard byte budget for a screenshot data URL; larger crops are dropped. */
  screenshotMaxBytes: 2 * 1024 * 1024,
} as const;

/** Attribute names copied into the payload. Everything else is dropped. */
export const GRAB_SAFE_ATTRIBUTE_NAMES = new Set([
  "id",
  "class",
  "name",
  "type",
  "role",
  "href",
  "src",
  "alt",
  "title",
  "placeholder",
  "for",
  "action",
  "method",
]);

/** aria-* attributes are always kept. */
export function isAriaAttribute(name: string): boolean {
  return name.startsWith("aria-");
}

/**
 * Substrings that mark a value as credential-shaped. Deliberately narrow:
 * broad words like "code" or "state" match ordinary CSS classes and would
 * degrade the extraction.
 */
export const GRAB_SECRET_PATTERNS = [
  "access_token",
  "auth_token",
  "api_key",
  "apikey",
  "client_secret",
  "oauth_state",
  "x-amz-",
  "session_id",
  "sessionid",
  "csrf",
  "secret",
  "password",
  "passwd",
  "token",
];

// Page preview with Design Mode.
//
// A minimal browser: address bar, back/forward/reload, and an Annotate toggle.
// The page renders in a <webview> with its own session partition and no node
// integration; links that leave the page and downloads go to the system
// browser. Annotate injects the shared grab script, and a click lands in the
// current issue's comment composer.

import {
  useCallback,
  useEffect,
  useRef,
  useState,
  type FormEvent,
  type RefObject,
} from "react";
import { toast } from "sonner";
import {
  ArrowLeft,
  ArrowRight,
  ExternalLink,
  LocateFixed,
  RotateCw,
} from "@multica/ui/icons";
import { cn } from "@multica/ui/lib/utils";
import { useT } from "@multica/views/i18n";
import { clampGrabPayload } from "@shared/element-grab/clamp-grab-payload";
import { GRAB_GUEST_SCRIPT } from "@shared/element-grab/grab-script";
import { parseGrabReport } from "@shared/element-grab/parse-grab-report";
import type { GrabPayload, GrabScreenshot } from "@shared/element-grab/grab-types";
import { useAnnotationStore } from "@/stores/annotation-store";
import { NoteEditor } from "./note-editor";

const PREVIEW_PARTITION = "persist:multica-preview";

// The subset of Electron's <webview> this page uses. Declared as its own type
// rather than extending HTMLElement: Electron's WebviewTag overloads
// addEventListener, and intersecting with it makes every listener uncallable.
interface PreviewWebview extends HTMLElement {
  src: string;
  canGoBack: () => boolean;
  canGoForward: () => boolean;
  goBack: () => void;
  goForward: () => void;
  reload: () => void;
  stop: () => void;
  getURL: () => string;
  getWebContentsId: () => number;
  executeJavaScript: (code: string) => Promise<unknown>;
}

/** http(s) only. Anything else is refused rather than handed to the webview. */
export function normalizePreviewUrl(input: string): string | null {
  const trimmed = input.trim();
  if (!trimmed) return null;
  const withScheme = /^[a-z][a-z0-9+.-]*:/i.test(trimmed) ? trimmed : `https://${trimmed}`;
  try {
    const url = new URL(withScheme);
    if (url.protocol !== "http:" && url.protocol !== "https:") return null;
    return url.toString();
  } catch {
    return null;
  }
}

export function PagePreview({ tabId }: { tabId: string; issueId?: string }) {
  const { t } = useT("layout");
  const webviewRef = useRef<PreviewWebview | null>(null);
  const guestReadyRef = useRef(false);
  const [guestReady, setGuestReady] = useState(false);
  const [address, setAddress] = useState("");
  const [loadedUrl, setLoadedUrl] = useState<string | null>(null);
  const [annotate, setAnnotate] = useState(false);
  const [canBack, setCanBack] = useState(false);
  const [canForward, setCanForward] = useState(false);
  const [editor, setEditor] = useState<{ id?: string; payload: GrabPayload; screenshot: GrabScreenshot | null; x: number; y: number } | null>(null);
  const [saving, setSaving] = useState(false);
  const annotations = useAnnotationStore((s) => s.annotations);

  const addAnnotation = useAnnotationStore((s) => s.add);

  const syncNavigation = useCallback(() => {
    const webview = webviewRef.current;
    if (!webview || !guestReadyRef.current || !webview.isConnected) return;
    setCanBack(webview.canGoBack());
    setCanForward(webview.canGoForward());
    const url = webview.getURL();
      if (url && url !== "about:blank") setAddress(url);
  }, []);

  const navigate = useCallback((raw: string) => {
    const url = normalizePreviewUrl(raw);
    if (!url) {
      toast.error(t(($) => $.preview.invalid_url));
      return;
    }
    if (url !== loadedUrl) {
      guestReadyRef.current = false;
      setGuestReady(false);
      setLoadedUrl(url);
    }
    setAnnotate(false);
    setAddress(url);
  }, [t, loadedUrl]);

  const onSubmit = (event: FormEvent) => {
    event.preventDefault();
    navigate(address);
  };

  // Wire the webview once it has a document. http(s) navigations stay inside
  // the preview; any other scheme is stopped and handed to the system browser.
  // `will-navigate` cannot be cancelled on a <webview>, so the redirect happens
  // on `did-start-navigation`, which fires for every frame navigation.
  useEffect(() => {
    const webview = webviewRef.current;
    if (!webview || !loadedUrl) return;

    const onNavigate = () => {
      syncNavigation();
    };
    const onReady = () => {
      guestReadyRef.current = true;
      setGuestReady(true);
      syncNavigation();
    };
    const onStartNavigation = (event: Event) => {
      setEditor(null);
      const detail = event as Event & { url?: string; isMainFrame?: boolean };
      const url = detail.url ?? "";
      if (!url || detail.isMainFrame === false) return;
      if (url.startsWith("http://") || url.startsWith("https://")) {
        if (!(event as Event & { isInPlace?: boolean }).isInPlace) {
          guestReadyRef.current = false;
          setGuestReady(false);
        }
        return;
      }
      if (guestReadyRef.current && webview.isConnected) webview.stop();
      void window.desktopAPI.openExternal(url);
    };

    webview.addEventListener("dom-ready", onReady);
    webview.addEventListener("did-navigate", onNavigate);
    webview.addEventListener("did-navigate-in-page", onNavigate);
    webview.addEventListener("did-finish-load", onNavigate);
    webview.addEventListener("did-start-navigation", onStartNavigation);
    return () => {
      guestReadyRef.current = false;
      webview.removeEventListener("dom-ready", onReady);
      webview.removeEventListener("did-navigate", onNavigate);
      webview.removeEventListener("did-navigate-in-page", onNavigate);
      webview.removeEventListener("did-finish-load", onNavigate);
      webview.removeEventListener("did-start-navigation", onStartNavigation);
    };
  }, [loadedUrl, syncNavigation]);

  useEffect(() => {
    const webview = webviewRef.current;
    if (!webview || !guestReady || !loadedUrl) return;
    let disposed = false;
    void (async () => {
      try {
        await webview.executeJavaScript(GRAB_GUEST_SCRIPT);
        if (disposed) return;
        const current = new URL(webview.getURL()); current.search = ""; current.hash = "";
        const notes = annotations.filter((a) => a.tabId === tabId).map((a, index) => ({
          id: a.id, number: index + 1, note: a.note, selector: a.payload.target.selector, url: a.payload.page.sanitizedUrl,
        })).filter((a) => a.url === current.toString());
        await webview.executeJavaScript(`window.__multicaGrab?.setBadges(${JSON.stringify(notes)})`);
      } catch { /* A navigation or missing selector is a silent downgrade. */ }
    })();
    const badge = (event: Event) => {
      const report = parseGrabReport((event as Event & { message?: string }).message ?? "");
      if (report?.type !== "badge") return;
      const note = useAnnotationStore.getState().annotations.find((a) => a.tabId === tabId && a.id === report.id);
      if (note) setEditor({ id: note.id, payload: note.payload, screenshot: null, x: report.x, y: report.y });
    };
    webview.addEventListener("console-message", badge);
    return () => { disposed = true; webview.removeEventListener("console-message", badge); };
  }, [annotations, tabId, guestReady, loadedUrl, address]);

  // Annotate toggles the guest picker and listens for its reports.
  useEffect(() => {
    const webview = webviewRef.current;
    if (!webview || !loadedUrl || !guestReady) return;
    const isReady = () => guestReadyRef.current && webview.isConnected;
    if (!annotate) {
      void disarmGuest(webview, isReady);
      return;
    }

    let disposed = false;
    void armGuest(webview, isReady);

    // The guest script reports by logging a prefixed line. The <webview> tag
    // forwards that console line here as a DOM event; the page itself holds no
    // reference to anything of ours.
    const onConsole = (event: Event) => {
      const report = parseGrabReport((event as Event & { message?: string }).message ?? "");
      if (!report || disposed) return;
      if (report.type === "exited") {
        setAnnotate(false);
        return;
      }
      if (report.type !== "selected") return;
      const payload = clampGrabPayload(report.payload);
      if (!payload) return;
      void captureSelection(webview, payload).then((screenshot) => {
        if (disposed) return;
        setEditor({ payload, screenshot, x: payload.target.rectViewport.x, y: payload.target.rectViewport.y + payload.target.rectViewport.height });
      });
    };
    webview.addEventListener("console-message", onConsole);

    return () => {
      disposed = true;
      webview.removeEventListener("console-message", onConsole);
      void disarmGuest(webview, isReady);
    };
  }, [annotate, loadedUrl, guestReady, tabId, addAnnotation, t]);

  return (
    <div className="flex h-full min-h-0 flex-col">
      <form
        onSubmit={onSubmit}
        className="flex items-center gap-1 border-b px-2 py-1.5"
        style={{ WebkitAppRegion: "no-drag" } as React.CSSProperties}
      >
        <ToolbarButton
          label={t(($) => $.preview.back)}
          disabled={!guestReady || !canBack}
          onClick={() => guestReadyRef.current && webviewRef.current?.goBack()}
        >
          <ArrowLeft className="size-4" />
        </ToolbarButton>
        <ToolbarButton
          label={t(($) => $.preview.forward)}
          disabled={!guestReady || !canForward}
          onClick={() => guestReadyRef.current && webviewRef.current?.goForward()}
        >
          <ArrowRight className="size-4" />
        </ToolbarButton>
        <ToolbarButton
          label={t(($) => $.preview.reload)}
          disabled={!guestReady}
          onClick={() => guestReadyRef.current && webviewRef.current?.reload()}
        >
          <RotateCw className="size-4" />
        </ToolbarButton>
        <input
          value={address}
          onChange={(event) => setAddress(event.target.value)}
          placeholder={t(($) => $.preview.address_placeholder)}
          spellCheck={false}
          aria-label={t(($) => $.preview.address_placeholder)}
          className="mx-1 h-7 min-w-0 flex-1 rounded-md bg-muted/60 px-2 text-body outline-none focus:ring-1 focus:ring-ring"
        />
        <ToolbarButton
          label={t(($) => $.preview.annotate)}
          pressed={annotate}
          disabled={!guestReady}
          onClick={() => setAnnotate((on) => !on)}
        >
          <LocateFixed className="size-4" />
        </ToolbarButton>
        <ToolbarButton
          label={t(($) => $.preview.open_external)}
          disabled={!loadedUrl}
          onClick={() => loadedUrl && void window.desktopAPI.openExternal(loadedUrl)}
        >
          <ExternalLink className="size-4" />
        </ToolbarButton>
      </form>

      <div className="relative min-h-0 flex-1 in-[[data-resizing=row]]:pointer-events-none">
        {loadedUrl ? (
          <webview
            ref={webviewRef as unknown as RefObject<HTMLElement | null>}
            src={loadedUrl}
            partition={PREVIEW_PARTITION}
            className="size-full"
            style={{ display: "inline-flex", width: "100%", height: "100%" }}
          />
        ) : (
          <div className="flex h-full items-center justify-center text-body text-muted-foreground">
            {t(($) => $.preview.empty)}
          </div>
        )}
        {editor && <div className="absolute z-30 max-w-full" style={{ left: Math.max(0, Math.min(editor.x, (webviewRef.current?.clientWidth ?? 400) - 384)), top: Math.max(0, Math.min(editor.y + 4, (webviewRef.current?.clientHeight ?? 220) - 140)) }}>
          <NoteEditor key={editor.id ?? "new"} initialNote={annotations.find((a) => a.id === editor.id)?.note ?? ""} disabled={saving}
            onCancel={() => setEditor(null)} onRemove={editor.id ? () => { useAnnotationStore.getState().remove(editor.id!); setEditor(null); } : undefined}
            onSave={(note) => {
              setSaving(true);
              try {
                if (editor.id) useAnnotationStore.getState().updateNote(editor.id, note);
                else if (!addAnnotation({ tabId, payload: editor.payload, screenshot: editor.screenshot, note })) { toast.error(t(($) => $.preview.tray_full)); return; }
                setEditor(null);
              } finally { setSaving(false); }
            }} />
        </div>}
      </div>

    </div>
  );
}

function ToolbarButton({
  label,
  disabled,
  pressed,
  onClick,
  children,
}: {
  label: string;
  disabled?: boolean;
  pressed?: boolean;
  onClick: () => void;
  children: React.ReactNode;
}) {
  return (
    <button
      type="button"
      aria-label={label}
      aria-pressed={pressed}
      title={label}
      disabled={disabled}
      onClick={onClick}
      className={cn(
        "flex size-7 shrink-0 items-center justify-center rounded-md text-muted-foreground transition-colors",
        "hover:bg-muted/60 hover:text-foreground disabled:pointer-events-none disabled:opacity-40",
        pressed && "bg-primary/15 text-primary",
      )}
    >
      {children}
    </button>
  );
}

/** Disarm only a live document; detachment is harmless. */
async function disarmGuest(webview: PreviewWebview, isReady: () => boolean): Promise<void> {
  try {
    if (!isReady()) return;
    await webview.executeJavaScript("window.__multicaGrab && window.__multicaGrab.disarm()");
  } catch {
    // Navigation or detachment can race with cleanup.
  }
}

/** Inject the grab script and arm it. Re-run after every navigation. */
async function armGuest(webview: PreviewWebview, isReady: () => boolean): Promise<void> {
  try {
    if (!isReady()) return;
    await webview.executeJavaScript(GRAB_GUEST_SCRIPT);
    if (!isReady()) return;
    await webview.executeJavaScript("window.__multicaGrab && window.__multicaGrab.arm()");
  } catch {
    // The page navigated away mid-injection. The next load retries.
  }
}

/** Crop the selected element. A failed capture still keeps the note. */
async function captureSelection(
  webview: PreviewWebview,
  payload: GrabPayload,
): Promise<GrabScreenshot | null> {
  const capture = window.desktopAPI.capturePreviewElement;
  if (!capture) return null;
  let webContentsId: number;
  try {
    webContentsId = webview.getWebContentsId();
  } catch {
    return null;
  }
  try {
    const result = await capture({
      webContentsId,
      rect: payload.target.rectViewport,
      devicePixelRatio: payload.page.devicePixelRatio || 1,
    });
    if (!result.ok) return null;
    return { mimeType: "image/png", dataUrl: result.dataUrl, width: result.width, height: result.height };
  } catch {
    return null;
  }
}

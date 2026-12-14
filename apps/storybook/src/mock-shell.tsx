import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useLayoutEffect,
  useMemo,
  useState,
  type ReactNode,
} from "react";
import { Moon, RotateCw, Sun } from "@multica/ui/icons";
import { Button } from "@multica/ui/components/ui/button";
import { TooltipProvider } from "@multica/ui/components/ui/tooltip";
import { cn } from "@multica/ui/lib/utils";

export interface MockOption {
  id: string;
  label: string;
  badge?: string;
}

export interface MockLocale {
  id: string;
  label: string;
}

export type MockTheme = "light" | "dark";

export interface MockControls {
  option: string;
  setOption: (id: string) => void;
  theme: MockTheme;
  setTheme: (theme: MockTheme) => void;
  locale: string;
  setLocale: (id: string) => void;
  latencyMs: number;
  setLatencyMs: (ms: number) => void;
  resetCount: number;
  reset: () => void;
  shotMode: boolean;
}

export interface MockShellProps {
  /** Short prototype title displayed in the top control bar. */
  title?: string;
  /** Design options shown as a top segmented switcher (synced to `?s=`). */
  options?: readonly MockOption[];
  defaultOption?: string;
  /** Optional locale switcher (synced to `?lang=`). */
  locales?: readonly MockLocale[];
  defaultLocale?: string;
  /** Optional simulated network latency presets in milliseconds (e.g. `[0, 250, 600]`). */
  latencies?: readonly number[];
  defaultLatency?: number;
  defaultTheme?: MockTheme;
  /** Short interactive hint shown on the right side of the bar on wide viewports. */
  hint?: string;
  /** Additional className applied to the stage wrapper below the control bar. */
  stageClassName?: string;
  children: ReactNode | ((controls: MockControls) => ReactNode);
}

const MockControlsContext = createContext<MockControls | null>(null);

export function useMockControls(): MockControls {
  const ctx = useContext(MockControlsContext);
  if (!ctx) {
    throw new Error("useMockControls must be used inside <MockShell>");
  }
  return ctx;
}

function readSearchParams(): URLSearchParams {
  if (typeof window === "undefined") return new URLSearchParams();
  return new URLSearchParams(window.location.search);
}

function syncQueryParams(params: Record<string, string | null>): void {
  if (typeof window === "undefined") return;
  try {
    const next = new URLSearchParams(window.location.search);
    for (const [key, value] of Object.entries(params)) {
      if (value === null || value === "") next.delete(key);
      else next.set(key, value);
    }
    const qs = next.toString();
    const target = `${qs ? `?${qs}` : ""}${window.location.hash}`;
    window.history.replaceState(window.history.state, "", target || window.location.pathname);
  } catch {
    // Opaque sandbox origins without History API rewrite simply keep local state.
  }
}

function pickInitialOption(
  options: readonly MockOption[] | undefined,
  defaultOption: string | undefined,
  params: URLSearchParams,
): string {
  const fromUrl = params.get("s") ?? params.get("opt");
  if (fromUrl && (!options || options.some((o) => o.id === fromUrl))) {
    return fromUrl;
  }
  if (defaultOption) return defaultOption;
  return options?.[0]?.id ?? "default";
}

function pickInitialLocale(
  locales: readonly MockLocale[] | undefined,
  defaultLocale: string | undefined,
  params: URLSearchParams,
): string {
  const fromUrl = params.get("lang");
  if (fromUrl && (!locales || locales.some((l) => l.id === fromUrl))) {
    return fromUrl;
  }
  if (defaultLocale) return defaultLocale;
  return locales?.[0]?.id ?? "zh-CN";
}

function pickInitialTheme(defaultTheme: MockTheme, params: URLSearchParams): MockTheme {
  const fromUrl = params.get("theme");
  if (fromUrl === "dark" || fromUrl === "light") return fromUrl;
  return defaultTheme;
}

function pickInitialLatency(
  latencies: readonly number[] | undefined,
  defaultLatency: number | undefined,
  params: URLSearchParams,
): number {
  const raw = params.get("latency");
  if (raw !== null && raw !== "") {
    const parsed = Number(raw);
    if (Number.isFinite(parsed) && parsed >= 0) return parsed;
  }
  if (typeof defaultLatency === "number") return defaultLatency;
  return latencies?.[0] ?? 0;
}

/**
 * Shared frame for self-contained interactive UI mockups (`pnpm mock:build`).
 *
 * Keeps the control strip in normal flow above the product stage (never
 * overlapping product headers), syncs active options with `?s=` for Multica's
 * HTML preview address bar, hides itself completely under `?shot=1`, and never
 * touches storage APIs so it runs cleanly inside `sandbox="allow-scripts"`.
 */
export function MockShell({
  title,
  options,
  defaultOption,
  locales,
  defaultLocale,
  latencies,
  defaultLatency,
  defaultTheme = "light",
  hint,
  stageClassName,
  children,
}: MockShellProps) {
  const initialParams = useMemo(() => readSearchParams(), []);
  const shotMode = initialParams.has("shot");

  const [option, setOptionState] = useState(() =>
    pickInitialOption(options, defaultOption, initialParams),
  );
  const [theme, setThemeState] = useState<MockTheme>(() =>
    pickInitialTheme(defaultTheme, initialParams),
  );
  const [locale, setLocaleState] = useState(() =>
    pickInitialLocale(locales, defaultLocale, initialParams),
  );
  const [latencyMs, setLatencyMsState] = useState(() =>
    pickInitialLatency(latencies, defaultLatency, initialParams),
  );
  const [resetCount, setResetCount] = useState(0);

  useLayoutEffect(() => {
    const root = document.documentElement;
    root.classList.toggle("dark", theme === "dark");
    root.classList.toggle("theme-dark", theme === "dark");
    root.classList.toggle("theme-light", theme === "light");
    root.lang = locale;
  }, [theme, locale]);

  useEffect(() => {
    if (shotMode) return;
    syncQueryParams({
      s: options && options.length > 0 ? option : null,
      theme: theme === defaultTheme ? null : theme,
      lang: locales && locales.length > 0 && locale !== (defaultLocale ?? locales[0]?.id) ? locale : null,
    });
  }, [option, theme, locale, options, locales, defaultTheme, defaultLocale, shotMode]);

  const setOption = useCallback((id: string) => setOptionState(id), []);
  const setTheme = useCallback((next: MockTheme) => setThemeState(next), []);
  const setLocale = useCallback((id: string) => setLocaleState(id), []);
  const setLatencyMs = useCallback((ms: number) => setLatencyMsState(ms), []);
  const reset = useCallback(() => setResetCount((c) => c + 1), []);

  const controls = useMemo<MockControls>(
    () => ({
      option,
      setOption,
      theme,
      setTheme,
      locale,
      setLocale,
      latencyMs,
      setLatencyMs,
      resetCount,
      reset,
      shotMode,
    }),
    [option, setOption, theme, setTheme, locale, setLocale, latencyMs, setLatencyMs, resetCount, reset, shotMode],
  );

  const isZh = locale.toLowerCase().startsWith("zh");

  return (
    <TooltipProvider>
      <MockControlsContext.Provider value={controls}>
        <div
          className="flex min-h-screen w-full flex-col bg-page-canvas font-sans text-foreground antialiased"
          data-mock-shell=""
          data-mock-option={option}
          data-mock-theme={theme}
        >
          {!shotMode && (
            <nav
              aria-label={title ?? (isZh ? "原型控制栏" : "Prototype controls")}
              className="flex shrink-0 items-center justify-between gap-3 overflow-x-auto border-b border-border bg-surface px-3 py-1.5 text-caption"
              data-mock-bar=""
            >
              <div className="flex shrink-0 items-center gap-2" data-mock-bar-left="">
                {title && (
                  <span className="hidden max-w-48 shrink-0 truncate font-medium text-foreground sm:inline">
                    {title}
                  </span>
                )}
                {options && options.length > 0 && (
                  <div
                    role="tablist"
                    aria-label={isZh ? "设计方案" : "Design options"}
                    className="flex shrink-0 items-center gap-0.5 rounded-lg bg-muted p-0.5"
                  >
                    {options.map((item) => {
                      const active = item.id === option;
                      return (
                        <button
                          key={item.id}
                          type="button"
                          role="tab"
                          aria-selected={active}
                          data-mock-option-tab={item.id}
                          onClick={() => setOption(item.id)}
                          className={cn(
                            "flex shrink-0 items-center gap-1.5 whitespace-nowrap rounded-md px-2.5 py-1 text-caption font-medium transition-colors motion-reduce:transition-none focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring",
                            active
                              ? "bg-surface-raised text-foreground shadow-surface"
                              : "text-muted-foreground hover:text-foreground",
                          )}
                        >
                          <span>{item.label}</span>
                          {item.badge && (
                            <span
                              className={cn(
                                "rounded-xs px-1 py-0.5 text-micro leading-none",
                                active
                                  ? "bg-brand/15 text-brand"
                                  : "bg-accent text-muted-foreground",
                              )}
                            >
                              {item.badge}
                            </span>
                          )}
                        </button>
                      );
                    })}
                  </div>
                )}
              </div>

              <div className="flex shrink-0 items-center gap-1.5" data-mock-bar-right="">
                {hint && (
                  <span className="hidden whitespace-nowrap text-caption text-muted-foreground 2xl:inline">
                    {hint}
                  </span>
                )}

                {latencies && latencies.length > 0 && (
                  <div
                    className="flex shrink-0 items-center gap-0.5 rounded-lg bg-muted p-0.5"
                    aria-label={isZh ? "网络延迟" : "Network latency"}
                  >
                    {latencies.map((ms) => {
                      const active = ms === latencyMs;
                      return (
                        <button
                          key={ms}
                          type="button"
                          data-mock-latency={ms}
                          aria-pressed={active}
                          onClick={() => setLatencyMs(ms)}
                          className={cn(
                            "shrink-0 whitespace-nowrap rounded-md px-2 py-1 text-caption tabular-nums transition-colors motion-reduce:transition-none focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring",
                            active
                              ? "bg-surface-raised font-medium text-foreground shadow-surface"
                              : "text-muted-foreground hover:text-foreground",
                          )}
                        >
                          {ms === 0 ? "0ms" : `${ms}ms`}
                        </button>
                      );
                    })}
                  </div>
                )}

                {locales && locales.length > 1 && (
                  <div
                    className="flex shrink-0 items-center gap-0.5 rounded-lg bg-muted p-0.5"
                    aria-label={isZh ? "语言" : "Language"}
                  >
                    {locales.map((item) => {
                      const active = item.id === locale;
                      return (
                        <button
                          key={item.id}
                          type="button"
                          data-mock-locale={item.id}
                          aria-pressed={active}
                          onClick={() => setLocale(item.id)}
                          className={cn(
                            "shrink-0 whitespace-nowrap rounded-md px-2 py-1 text-caption transition-colors motion-reduce:transition-none focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring",
                            active
                              ? "bg-surface-raised font-medium text-foreground shadow-surface"
                              : "text-muted-foreground hover:text-foreground",
                          )}
                        >
                          {item.label}
                        </button>
                      );
                    })}
                  </div>
                )}

                <Button
                  type="button"
                  variant="ghost"
                  size="sm"
                  className="h-7 shrink-0 gap-1.5 px-2 text-caption text-muted-foreground hover:text-foreground"
                  data-mock-theme-toggle=""
                  onClick={() => setTheme(theme === "dark" ? "light" : "dark")}
                >
                  {theme === "dark" ? <Sun className="size-3.5" /> : <Moon className="size-3.5" />}
                  <span>{theme === "dark" ? (isZh ? "浅色" : "Light") : isZh ? "深色" : "Dark"}</span>
                </Button>

                <Button
                  type="button"
                  variant="ghost"
                  size="sm"
                  className="h-7 shrink-0 gap-1 px-2 text-caption text-muted-foreground hover:text-foreground"
                  data-mock-reset=""
                  onClick={reset}
                >
                  <RotateCw className="size-3.5" />
                  <span>{isZh ? "重置" : "Reset"}</span>
                </Button>
              </div>
            </nav>
          )}

          <div
            key={resetCount}
            data-mock-stage=""
            className={cn("flex min-h-0 flex-1 flex-col", stageClassName)}
          >
            {typeof children === "function" ? children(controls) : children}
          </div>
        </div>
      </MockControlsContext.Provider>
    </TooltipProvider>
  );
}

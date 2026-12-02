import type { Metadata, Viewport } from "next";
import Script from "next/script";
import { ThemeProvider } from "@/components/theme-provider";
import { Toaster } from "@multica/ui/components/ui/sonner";
import { WebProviders } from "@/components/web-providers";
import { getRequestLocale } from "@/lib/request-locale";
import { HTML_LANG } from "@/lib/html-lang";
import { SITE_TITLE, TITLE_TEMPLATE } from "@/platform/document-title";
import {
  resolveBrowserApiBaseUrl,
  resolveBrowserWsUrl,
  resolveDevRemoteApiUrl,
} from "@/config/runtime-urls";
import "./globals.css";

export const viewport: Viewport = {
  width: "device-width",
  initialScale: 1,
  // Draw under the camera, rounded corners and home indicator instead of
  // letterboxing the page inside the safe area. Without it iOS reports every
  // env(safe-area-inset-*) as 0. globals.css keeps content clear of those
  // regions.
  viewportFit: "cover",
  themeColor: [
    { media: "(prefers-color-scheme: light)", color: "#ffffff" },
    { media: "(prefers-color-scheme: dark)", color: "#05070b" },
  ],
};

export const metadata: Metadata = {
  metadataBase: new URL("http://127.0.0.1:38130"),
  title: {
    default: SITE_TITLE,
    template: TITLE_TEMPLATE,
  },
  description:
    "Source-available platform that turns coding agents into real teammates. Assign tasks, track progress, compound skills.",
  icons: {
    icon: [{ url: "/favicon.svg", type: "image/svg+xml" }],
    shortcut: ["/favicon.svg"],
    // iOS never reads the manifest's icons for the home screen; it needs its
    // own opaque, full-bleed square and rounds the corners itself.
    apple: [{ url: "/icons/apple-touch-icon.png", sizes: "180x180" }],
  },
  // Home-screen behaviour: launch without browser chrome, and label the icon
  // "Multica" rather than the long SEO <title>. `capable` renders the
  // standardised `mobile-web-app-capable` tag — Next 16 no longer emits the
  // deprecated apple-prefixed spelling, so iOS standalone rides on the
  // manifest's `display` instead (honoured since iOS 16.4).
  appleWebApp: {
    capable: true,
    title: "Multica",
    // `default` keeps the web view below the status bar, which iOS paints in
    // the theme colour with legible text. `black-translucent` would put the
    // page under it too, but always draws the status text white, unreadable
    // on the light themes.
    statusBarStyle: "default",
  },
  openGraph: {
    type: "website",
    siteName: "Multica",
    locale: "en_US",
  },
  twitter: {
    card: "summary_large_image",
    site: "@multica_hq",
    creator: "@multica_hq",
  },
  alternates: {
    canonical: "/",
  },
  robots: {
    index: true,
    follow: true,
  },
};

export default async function RootLayout({
  children,
}: {
  children: React.ReactNode;
}) {
  const locale = await getRequestLocale();
  const apiBaseUrl = resolveBrowserApiBaseUrl(process.env);
  const wsUrl = resolveBrowserWsUrl(process.env);
  const personal = process.env.NEXT_PUBLIC_MULTICA_PERSONAL === "1";
  // Dev toolbar: a status bar pinned to the bottom of the window. Opt-in per
  // developer with VITE_DEV_TOOLBAR=1, the same convention and var prefix as
  // react-grab below, so one variable enables it on web and desktop. Without
  // an explicit API URL the browser goes through the dev proxy, so the
  // toolbar reports the proxy's upstream.
  const devToolbarApiUrl =
    process.env.NODE_ENV === "development" && process.env.VITE_DEV_TOOLBAR
      ? apiBaseUrl || resolveDevRemoteApiUrl(process.env)
      : undefined;

  return (
    <html
      lang={HTML_LANG[locale]}
      suppressHydrationWarning
      className="antialiased font-sans h-full"
    >
      <body className="h-full overflow-hidden">
        {personal && <Script src="/personal-navigation.js" strategy="beforeInteractive" />}
        <ThemeProvider>
          <WebProviders
            locale={locale}
            apiBaseUrl={apiBaseUrl}
            wsUrl={wsUrl}
            devToolbarApiUrl={devToolbarApiUrl}
          >
            {children}
          </WebProviders>
          <Toaster />
        </ThemeProvider>
      </body>
    </html>
  );
}

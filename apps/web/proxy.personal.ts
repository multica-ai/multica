import { NextResponse, type NextFetchEvent, type NextRequest } from "next/server";
import { LOCALE_COOKIE } from "@multica/core/i18n";
import { MULTICA_LOCALE_HEADER, resolveLocaleFromSignals } from "./lib/locale-routing";
import { runtimeRewriteDestination } from "./config/runtime-urls";

// Do not import the marketing router or its visit reporter in a personal build.
export function proxy(req: NextRequest, _event?: NextFetchEvent) {
  const { pathname } = req.nextUrl;
  if (/^\/(?:join|invite|invitations|billing|onboarding|lark|dingtalk|slack|wecom|telegram|weixin|workspaces\/new|auth\/callback)(?:\/|$)/.test(pathname)) {
    return new NextResponse(null, { status: 404 });
  }
  const dest = runtimeRewriteDestination(pathname, process.env);
  if (dest) {
    const url = new URL(dest);
    if (!["127.0.0.1", "backend"].includes(url.hostname) || url.protocol !== "http:") {
      return new NextResponse(null, { status: 403 });
    }
    url.search = req.nextUrl.search;
    return NextResponse.rewrite(url);
  }
  const slug = req.cookies.get("last_workspace_slug")?.value;
  const legacy = /^\/(?:issues|projects|agents|squads|inbox|my-issues|autopilots|runtimes|skills|settings|usage)(?:\/|$)/.test(pathname);
  if (pathname === "/" || legacy) {
    const url = req.nextUrl.clone();
    url.pathname = slug && req.cookies.has("multica_auth")
      ? `/${encodeURIComponent(slug)}${legacy ? pathname : "/issues"}` : "/login";
    return NextResponse.redirect(url);
  }
  const headers = new Headers(req.headers);
  headers.set(MULTICA_LOCALE_HEADER, resolveLocaleFromSignals({
    cookieLocale: req.cookies.get(LOCALE_COOKIE)?.value,
    acceptLanguage: headers.get("accept-language"),
  }));
  return NextResponse.next({ request: { headers } });
}

export const config = { matcher: [
  "/api", "/api/((?!upload-file(?:/|$)).*)", "/auth/:path*", "/v1/:path*",
  "/ws", "/collab", "/((?!api|v1|_next/static|_next/image|favicon.ico|.*\\.).*)",
] };

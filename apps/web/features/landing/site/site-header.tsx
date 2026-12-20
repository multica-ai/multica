"use client";

import { useEffect, useRef, useState } from "react";
import Link from "@/features/landing/components/landing-link";
import { Menu } from "@multica/ui/icons";
import { cn } from "@multica/ui/lib/utils";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from "@multica/ui/components/ui/dropdown-menu";
import { useAuthStore } from "@multica/core/auth";
import { docsHrefForLocale, useLocale } from "../i18n";
import { useDashboardCtaHref } from "../utils/use-dashboard-cta";
import { formatStarCount, useGithubStars } from "../utils/use-github-stars";
import { GitHubMark, githubUrl } from "../components/shared";
import { MulticaWordmark } from "@multica/ui/components/common/multica-wordmark";
import { ActionLink, focusRing } from "./primitives";
import { isLiveRoute } from "./sitemap";

const NAV_LINK = cn(
  "inline-flex h-site-control-sm items-center rounded-site-control px-3 text-site-small text-site-ink transition-colors hover:bg-site-hover",
  focusRing,
);

const MENU_ITEM = "rounded-site-inner px-2.5 py-2 text-site-small text-site-ink focus:bg-site-hover focus:text-site-ink";

export function SiteHeader() {
  const { locale, t } = useLocale();
  const labels = t.site.header;
  const docsHref = docsHrefForLocale(locale);
  const showPricing = isLiveRoute("/pricing");
  const user = useAuthStore((s) => s.user);
  const ctaHref = useDashboardCtaHref();
  const stars = useGithubStars();

  const [scrolled, setScrolled] = useState(false);
  const sentinelRef = useRef<HTMLDivElement>(null);

  useEffect(() => {
    const sentinel = sentinelRef.current;
    if (!sentinel) return;
    const observer = new IntersectionObserver(([entry]) =>
      setScrolled(!entry?.isIntersecting),
    );
    observer.observe(sentinel);
    return () => observer.disconnect();
  }, []);

  return (
    <>
      <div ref={sentinelRef} aria-hidden className="h-0" />
      <header
        className={cn(
          "sticky top-0 z-40 border-b bg-site-canvas transition-colors",
          scrolled ? "border-site-line" : "border-transparent",
        )}
      >
        <div className="mx-auto flex h-site-header w-full max-w-site-wide items-center justify-between gap-4 px-site-gutter">
          <div className="flex items-center gap-9">
            <Link
              href="/"
              aria-label={labels.home}
              className={cn("flex shrink-0 items-center rounded-sm", focusRing)}
            >
              <MulticaWordmark aria-hidden className="h-[22px] -translate-y-[3px] text-site-ink" />
            </Link>

            <nav aria-label={labels.navigation} className="hidden items-center gap-1 sm:flex">
              {showPricing ? (
                <Link href="/pricing" className={NAV_LINK}>
                  {t.site.nav.pricing}
                </Link>
              ) : null}
              <a href={docsHref} className={NAV_LINK}>
                {labels.docs}
              </a>
            </nav>
          </div>

          <div className="flex shrink-0 items-center gap-1.5">
            {/* Below sm the header has no room for the links themselves. Below
                360px it has no room for this button either; the footer still
                lists both pages there. */}
            <DropdownMenu>
              <DropdownMenuTrigger
                aria-label={labels.menu}
                className={cn(
                  "inline-flex size-site-control-sm items-center justify-center rounded-site-control text-site-ink transition-colors hover:bg-site-hover data-popup-open:bg-site-hover max-[359px]:hidden sm:hidden",
                  focusRing,
                )}
              >
                <Menu className="size-4" aria-hidden />
              </DropdownMenuTrigger>
              <DropdownMenuContent
                align="end"
                sideOffset={8}
                className="landing-light w-44 rounded-site-card bg-site-surface p-1.5 text-site-ink shadow-site-menu ring-site-line"
              >
                {showPricing ? (
                  <DropdownMenuItem className={MENU_ITEM} render={<Link href="/pricing" />}>
                    {t.site.nav.pricing}
                  </DropdownMenuItem>
                ) : null}
                <DropdownMenuItem className={MENU_ITEM} render={<a href={docsHref} />}>
                  {labels.docs}
                </DropdownMenuItem>
              </DropdownMenuContent>
            </DropdownMenu>
            <Link
              href={githubUrl}
              target="_blank"
              rel="noreferrer"
              aria-label={stars != null ? labels.githubStars.replace("{count}", formatStarCount(stars)) : "GitHub"}
              className={cn(
                "hidden h-site-control-sm items-center gap-1 rounded-site-control px-3 text-site-small text-site-ink transition-colors hover:bg-site-hover md:inline-flex",
                focusRing,
              )}
            >
              <GitHubMark className="size-4" />
              {stars != null ? (
                <span className="text-site-muted tabular-nums">{formatStarCount(stars)}</span>
              ) : null}
            </Link>
            {user ? null : (
              <ActionLink href="/login" tone="secondary">
                {labels.logIn}
              </ActionLink>
            )}
            <ActionLink href={ctaHref}>{user ? labels.dashboard : labels.getStarted}</ActionLink>
          </div>
        </div>
      </header>
    </>
  );
}

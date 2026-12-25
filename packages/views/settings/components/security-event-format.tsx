"use client";

import { useMemo, type ReactNode } from "react";
import { cn } from "@multica/ui/lib/utils";
import type { SecurityAuditEvent } from "@multica/core/types";
import { useLocale } from "../../i18n";

const KNOWN_PLATFORMS: Record<string, string> = {
  web: "Web",
  desktop: "Desktop",
  cli: "CLI",
  daemon: "Daemon",
  mobile: "Mobile",
};

/** The ISO 3166-1 alpha-2 code (or `private`) a GeoIP-enabled server records. */
export function eventCountry(event: Pick<SecurityAuditEvent, "details">): string | null {
  const value = event.details.country;
  return typeof value === "string" && value.trim() ? value.trim() : null;
}

/** `Desktop 1.4.2`, or the raw platform for clients this build does not know. */
export function clientLabel(event: Pick<SecurityAuditEvent, "client_platform" | "client_version">): string {
  const platform = event.client_platform?.trim() ?? "";
  const name = KNOWN_PLATFORMS[platform.toLowerCase()] ?? platform;
  return [name, event.client_version?.trim()].filter(Boolean).join(" ");
}

/** Localized country of an event, or null when the server recorded none. */
export function useCountryLabel(privateNetwork: string): (event: Pick<SecurityAuditEvent, "details">) => string | null {
  const locale = useLocale();
  return useMemo(() => {
    let regionNames: Intl.DisplayNames | null = null;
    try {
      regionNames = new Intl.DisplayNames([locale], { type: "region" });
    } catch {
      regionNames = null;
    }
    return (event) => {
      const code = eventCountry(event);
      if (!code) return null;
      if (code.toLowerCase() === "private") return privateNetwork;
      try {
        return regionNames?.of(code.toUpperCase()) ?? code;
      } catch {
        return code;
      }
    };
  }, [locale, privateNetwork]);
}

export function SeverityDot({ severity, label, className }: { severity: string; label: string; className?: string }) {
  return (
    <span
      role="img"
      aria-label={label}
      data-severity={severity}
      className={cn(
        "inline-block size-2 shrink-0 rounded-full",
        severity === "high"
          ? "bg-destructive"
          : severity === "medium"
            ? "bg-warning"
            : "bg-muted-foreground/40",
        className,
      )}
    />
  );
}

/** A small red marker for a notable signal on a row (new IP, new country). */
export function SignalBadge({ children }: { children: ReactNode }) {
  return (
    <span className="inline-flex h-4.5 shrink-0 items-center rounded-sm bg-destructive/10 px-1.5 text-micro font-medium text-destructive">
      {children}
    </span>
  );
}

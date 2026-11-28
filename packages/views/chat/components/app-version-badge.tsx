"use client";

export function AppVersionBadge({ version }: { version: string }) {
  const label = version.trim();
  if (!label) return null;
  return (
    <span
      data-app-version={label}
      className="max-w-40 shrink-0 truncate rounded-full border border-border/70 bg-muted/40 px-1.5 py-0.5 text-micro font-medium tabular-nums text-muted-foreground"
      title={label}
    >
      {label}
    </span>
  );
}

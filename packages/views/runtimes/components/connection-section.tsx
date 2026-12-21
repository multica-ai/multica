import type { ReactNode } from "react";
import { cn } from "@multica/ui/lib/utils";

export function ConnectionSection({
  title,
  count,
  actions,
  footer,
  className,
  titleClassName,
  children,
}: {
  title: string;
  count?: number;
  actions?: ReactNode;
  footer?: ReactNode;
  className?: string;
  titleClassName?: string;
  children: ReactNode;
}) {
  return (
    <section className={cn("rounded-lg border bg-card", className)}>
      <div className="flex min-h-10 items-center gap-2 border-b py-1.5 pl-4 pr-2">
        <h2 className={cn("text-caption font-semibold", titleClassName)}>
          {title}
        </h2>
        {count !== undefined && (
          <span className="text-caption tabular-nums text-muted-foreground">
            {count}
          </span>
        )}
        {actions && (
          <div className="ml-auto flex items-center gap-1.5">{actions}</div>
        )}
      </div>
      {children}
      {footer && (
        <div className="border-t px-4 py-2.5 text-caption text-muted-foreground">
          {footer}
        </div>
      )}
    </section>
  );
}

export function Fact({ label, children }: { label: string; children: ReactNode }) {
  return (
    <div className="min-w-0 px-4 py-3">
      <dt className="text-micro uppercase tracking-wider text-muted-foreground">
        {label}
      </dt>
      <dd className="mt-1 truncate text-body">{children}</dd>
    </div>
  );
}

import type { ReactNode } from "react";
import { cn } from "cn";

import { Skeleton } from "@/components/ui/skeleton";

// Section is a titled part of a page that sits on the page itself rather
// than in a card: a heading, an optional note and action, and its content.
// Charts in it draw their gaps in the page's color.
export function Section({ title, description, action, children, className, id }: { title: ReactNode; description?: ReactNode; action?: ReactNode; children: ReactNode; className?: string; id?: string }) {
  return (
    <section id={id} aria-label={typeof title === "string" ? title : undefined} className={cn("flex min-w-0 flex-col gap-3 [--chart-surface:var(--background)]", className)}>
      <div className="flex flex-col gap-2 sm:flex-row sm:items-end sm:justify-between sm:gap-6">
        <div className="min-w-0">
          <h2 className="text-section">{title}</h2>
          {description && <p className="text-xs text-muted-foreground">{description}</p>}
        </div>
        {action && <div className="shrink-0">{action}</div>}
      </div>
      {children}
    </section>
  );
}

// Figure is a headline number: its name, the number large and set in
// condensed tabular figures, and a line under it.
export function Figure({ label, value, sub, tone, loading }: { label: string; value: ReactNode; sub?: ReactNode; tone?: "alert"; loading?: boolean }) {
  return (
    <div className="flex min-w-0 flex-col gap-2">
      <span className="text-sm text-muted-foreground">{label}</span>
      {loading ? <Skeleton className="h-10 w-28" /> : <span className={cn("text-figure font-stretch-semi-condensed tabular-nums", tone === "alert" && "text-destructive")}>{value}</span>}
      {sub && <span className="truncate text-xs text-muted-foreground tabular-nums">{sub}</span>}
    </div>
  );
}

// Figures sets headline numbers side by side in one panel, two to a row
// on a phone and four on a wide screen.
export function Figures({ children, className }: { children: ReactNode; className?: string }) {
  return <div className={cn("grid grid-cols-2 gap-px overflow-hidden rounded-lg bg-border ring-1 ring-border lg:grid-cols-4 *:bg-card *:p-4 sm:*:p-5", className)}>{children}</div>;
}

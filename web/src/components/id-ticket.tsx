import type { LucideIcon } from "lucide-react";
import type { ReactNode } from "react";
import { cn } from "cn";

import { Skeleton } from "@/components/ui/skeleton";

const shape = "ticket mb-8 grid overflow-hidden rounded-3xl bg-ticket [--notch:12px] [--stub:11rem] max-sm:mask-none sm:grid-cols-[var(--stub)_minmax(0,1fr)] xl:[--stub:13rem]";

// Frame is what the stub of a ticket shows its mark in: a line with clipped
// corners, in the bronze of the drawing's fittings.
function Frame({ children }: { children: ReactNode }) {
  return (
    <span className="light relative grid aspect-[10/11] w-full max-w-32 place-items-center text-[#0f4f4f]" aria-hidden="true">
      <svg viewBox="0 0 160 176" className="absolute inset-0 size-full">
        <path d="M18 6H142A12 12 0 0 0 154 18V158A12 12 0 0 0 142 170H18A12 12 0 0 0 6 158V18A12 12 0 0 0 18 6Z" fill="none" stroke="#a9792f" strokeWidth="2.5" />
      </svg>
      {children}
    </span>
  );
}

// IdTicket heads the page of one thing: its mark or icon on the stub, and
// beside it its name, its state, what can be done with it and what is known
// of it. title names the browser's tab, if not name; tint
// colors the stub of what has a color of its own.
export function IdTicket({ name, title = name, icon: Icon, mark, description, status, actions, label, facts, note, tint }: { name: string; title?: string; icon?: LucideIcon; mark?: ReactNode; tint?: string; description?: ReactNode; status?: ReactNode; actions?: ReactNode; label: string; facts: [label: string, value: ReactNode][]; note?: ReactNode }) {
  return (
    <section className={shape}>
      <title>{`${title} · quay`}</title>
      <div className={cn("grid place-items-center border-dashed border-background p-6 max-sm:hidden sm:border-r-2", tint ?? "drawing")} aria-hidden={tint ? true : undefined}>
        {tint ? mark : <Frame>{mark ?? (Icon && <Icon className="size-14 stroke-[1.6]" />)}</Frame>}
      </div>
      <div className="flex min-w-0 flex-col justify-between gap-7 p-5 sm:p-8">
        <div className="flex flex-wrap items-start justify-between gap-4">
          <div className="min-w-0">
            <h1 className={cn("text-title break-words", name.length > 24 && "text-2xl")}>{name}</h1>
            {(status || description) && (
              <div className="mt-2 flex flex-wrap items-center gap-x-3 gap-y-1.5 text-sm text-muted-foreground">
                {status}
                {description}
              </div>
            )}
          </div>
          {actions && <div className="flex flex-wrap items-center gap-2">{actions}</div>}
        </div>
        <div>
          <dl aria-label={label} className="grid gap-x-8 gap-y-3 text-sm sm:grid-cols-2 sm:gap-y-4 lg:grid-cols-3">
            {facts.map(([label, value]) => (
              <div key={label} className="flex min-w-0 gap-0.5 sm:flex-col">
                <dt className="shrink-0 text-muted-foreground max-sm:w-28">{label}</dt>
                <dd className="min-w-0 font-medium break-words">{value || <span className="font-normal text-muted-foreground">—</span>}</dd>
              </div>
            ))}
          </dl>
          {note && <p className="mt-4 flex flex-wrap gap-x-4 text-xs text-muted-foreground">{note}</p>}
        </div>
      </div>
    </section>
  );
}

// IdTicketSkeleton is a ticket whose writing is on its way.
export function IdTicketSkeleton() {
  return (
    <div className={shape} role="status">
      <div className="drawing border-dashed border-background max-sm:hidden sm:border-r-2" />
      <div className="flex min-h-64 flex-col justify-between gap-7 p-6 sm:p-8">
        <Skeleton className="h-9 w-48 bg-ticket-line/60" />
        <div className="grid gap-4 sm:grid-cols-2 lg:grid-cols-3">
          {Array.from({ length: 6 }, (_, i) => (
            <Skeleton key={i} className="h-5 w-3/4 bg-ticket-line/60" />
          ))}
        </div>
      </div>
    </div>
  );
}

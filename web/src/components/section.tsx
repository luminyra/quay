import type { ReactNode } from "react";
import { cn } from "cn";

// The console's layout rules, so that every page is built of the same
// blocks on the sheet:
//
//   - a Section is what is known of a thing, or a list: a hairline frame, a
//     title in text-section with an optional note under it and an action at
//     its right, and the content;
//   - a Section whose content is a table is flush: the table runs to the
//     frame's edges, its first and last columns on the same gutter;
//   - settings are FormSections in a Settings list: no frames, each a row
//     with what it is at the left and its fields at the right;
//   - blocks are 24px apart (gap-6).

// Settings stacks FormSections, and Sections made row, with a rule between
// them.
export function Settings({ children }: { children: ReactNode }) {
  return <div className="flex flex-col divide-y border-t">{children}</div>;
}

// Row is a setting: its name and what it means, with anything to choose
// from under them, beside its content.
export function Row({ title, description, aside, children }: { title: string; description?: ReactNode; aside?: ReactNode; children: ReactNode }) {
  return (
    <section aria-label={title} className="grid min-w-0 grid-cols-1 gap-x-12 gap-y-5 py-8 lg:grid-cols-[minmax(0,17rem)_minmax(0,36rem)]">
      <div>
        <h2 className="text-section">{title}</h2>
        {description && <p className="mt-1 text-sm text-pretty text-muted-foreground">{description}</p>}
        {aside}
      </div>
      <div className="min-w-0">{children}</div>
    </section>
  );
}

// Aside is something short beside a page's main list, without a frame.
export function Aside({ title, description, children }: { title: string; description?: ReactNode; children: ReactNode }) {
  return (
    <section aria-label={title} className="min-w-0">
      <h2 className="text-section">{title}</h2>
      {description && <p className="mt-0.5 text-sm text-pretty text-muted-foreground">{description}</p>}
      <div className="mt-2">{children}</div>
    </section>
  );
}

// Section is a block of a page: a card with a title, an optional note and
// action, and its content.
export function Section({ title, description, action, children, className, id, flush }: { title: ReactNode; description?: ReactNode; action?: ReactNode; children: ReactNode; className?: string; id?: string; flush?: boolean }) {
  return (
    <section id={id} aria-label={typeof title === "string" ? title : undefined} className={cn("flex min-w-0 flex-col overflow-hidden rounded-2xl border bg-card", className)}>
      {/* A title alone sits on its action's middle; with a note it lines up
          with the action's top, the note under it. */}
      <div className={cn("flex flex-col gap-3 px-4 pt-5 sm:flex-row sm:px-6 sm:pt-6 sm:justify-between", description ? "sm:items-start" : "sm:min-h-14 sm:items-center sm:pt-4")}>
        <div className="min-w-0">
          <h2 className="text-section">{title}</h2>
          {description && <p className="mt-0.5 text-sm text-pretty text-muted-foreground">{description}</p>}
        </div>
        {action && <div className="flex shrink-0 flex-wrap items-center gap-2 [&>[data-variant=ghost]:last-child]:-mr-2.5">{action}</div>}
      </div>
      <div className={cn("flex min-w-0 flex-1 flex-col gap-4 pt-5", !flush && "px-4 pb-5 sm:px-6 sm:pb-6")}>{children}</div>
    </section>
  );
}

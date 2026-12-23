import { Inbox, type LucideIcon } from "lucide-react";
import type { CSSProperties, ReactNode } from "react";
import { cn } from "cn";

import { Empty, EmptyDescription, EmptyHeader, EmptyMedia } from "@/components/ui/empty";

// EmptyState is the one way the console says there is nothing to show:
// an icon on a blank ticket over a line of text, the same in tables and lists.
export function EmptyState({ children, icon: Icon = Inbox, className, style }: { children: ReactNode; icon?: LucideIcon; className?: string; style?: CSSProperties }) {
  return (
    <Empty className={cn("py-10", className)} style={style}>
      <EmptyHeader>
        <EmptyMedia>
          <span className="ticket grid h-12 w-20 grid-cols-[3.5rem_1fr] overflow-hidden rounded-lg bg-ticket text-muted-foreground [--notch:4px] [--stub:3.5rem]">
            <span className="grid place-items-center border-r-2 border-dashed border-card">
              <Icon className="size-5" />
            </span>
          </span>
        </EmptyMedia>
        <EmptyDescription className="text-pretty">{children}</EmptyDescription>
      </EmptyHeader>
    </Empty>
  );
}

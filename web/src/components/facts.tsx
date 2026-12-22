import type { ReactNode } from "react";

// Facts lists what is known of one thing: a label and its value to a row.
export function Facts({ items }: { items: { key: string; label: ReactNode; value: ReactNode }[] }) {
  return (
    <dl className="flex flex-col divide-y">
      {items.map(({ key, label, value }) => (
        <div key={key} className="flex min-h-11 flex-wrap items-center justify-between gap-x-6 gap-y-1 py-2 text-sm first:pt-0 last:pb-0">
          <dt className="text-muted-foreground">{label}</dt>
          <dd className="min-w-0 text-right break-words">{value}</dd>
        </div>
      ))}
    </dl>
  );
}

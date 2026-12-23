import { useMemo } from "react";
import { useTranslation } from "react-i18next";
import { cn } from "cn";

import { parseDiff } from "@/lib/diff";

// DiffView shows a unified diff of two TOML documents as GitHub does:
// each line with its numbers on both sides, added lines in green, removed
// ones in red, and the hunk headers between. Long lines scroll sideways
// rather than wrap, so the TOML keeps its shape on a phone.
export function DiffView({ diff, empty }: { diff: string; empty?: string }) {
  const { t } = useTranslation();
  const parsed = useMemo(() => parseDiff(diff), [diff]);
  if (parsed.hunks.length === 0) return <p className="px-6 pb-6 text-sm text-muted-foreground">{empty ?? t("diff.none")}</p>;
  return (
    <div className="flex flex-col">
      <div className="flex flex-wrap items-center gap-x-4 gap-y-1 border-y px-6 py-2 text-xs text-muted-foreground">
        <span className="font-mono">
          {parsed.from} → {parsed.to}
        </span>
        <span className="ml-auto tabular-nums">
          <span className="text-diff-add-ink">+{parsed.added}</span> <span className="text-diff-del-ink">−{parsed.removed}</span>
        </span>
      </div>
      <div className="overflow-x-auto outline-ring focus-visible:outline-2 focus-visible:-outline-offset-2" tabIndex={0}>
        <table className="w-full min-w-max border-collapse font-mono text-[12.5px] leading-5" aria-label={t("diff.label")}>
          <tbody>
            {parsed.hunks.map((h, i) => (
              <HunkRows key={i} header={h.header} lines={h.lines} />
            ))}
          </tbody>
        </table>
      </div>
    </div>
  );
}

function HunkRows({ header, lines }: ReturnType<typeof parseDiff>["hunks"][number]) {
  return (
    <>
      <tr className="bg-diff-hunk text-muted-foreground">
        <td colSpan={4} className="px-4 py-1 select-none">
          {header}
        </td>
      </tr>
      {lines.map((l, i) => (
        <tr key={i} className={cn(l.kind === "add" && "bg-diff-add", l.kind === "del" && "bg-diff-del")}>
          <td className="w-10 px-2 text-right text-muted-foreground select-none">{l.old ?? ""}</td>
          <td className="w-10 px-2 text-right text-muted-foreground select-none">{l.new ?? ""}</td>
          <td className={cn("w-5 text-center select-none", l.kind === "add" && "text-diff-add-ink", l.kind === "del" && "text-diff-del-ink")}>{l.kind === "add" ? "+" : l.kind === "del" ? "−" : ""}</td>
          <td className="pr-4 whitespace-pre">{l.text || " "}</td>
        </tr>
      ))}
    </>
  );
}

// CodeBlock shows a document as it is, with line numbers.
export function CodeBlock({ text, label }: { text: string; label: string }) {
  const lines = text.replace(/\n$/, "").split("\n");
  return (
    <div className="overflow-x-auto outline-ring focus-visible:outline-2 focus-visible:-outline-offset-2" tabIndex={0}>
      <table className="w-full min-w-max border-collapse font-mono text-[12.5px] leading-5" aria-label={label}>
        <tbody>
          {lines.map((l, i) => (
            <tr key={i}>
              <td className="w-10 px-2 text-right text-muted-foreground select-none">{i + 1}</td>
              <td className="pr-4 pl-2 whitespace-pre">{l || " "}</td>
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  );
}

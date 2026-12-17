// A unified diff as the control plane writes it, read into lines with
// their numbers on either side, for the diff view.

export interface DiffLine {
  kind: "add" | "del" | "context";
  text: string;
  // old and new are the line's numbers in the two documents.
  old?: number;
  new?: number;
}

export interface Hunk {
  header: string;
  lines: DiffLine[];
}

export interface ParsedDiff {
  from: string;
  to: string;
  hunks: Hunk[];
  added: number;
  removed: number;
}

export function parseDiff(text: string): ParsedDiff {
  const out: ParsedDiff = { from: "", to: "", hunks: [], added: 0, removed: 0 };
  let hunk: Hunk | null = null;
  let a = 0;
  let b = 0;
  const lines = text.split("\n");
  if (lines.at(-1) === "") lines.pop();
  for (const line of lines) {
    if (!hunk && line.startsWith("--- ")) {
      out.from = line.slice(4);
      continue;
    }
    if (!hunk && line.startsWith("+++ ")) {
      out.to = line.slice(4);
      continue;
    }
    const m = /^@@ -(\d+)(?:,\d+)? \+(\d+)(?:,\d+)? @@/.exec(line);
    if (m) {
      a = Number(m[1]);
      b = Number(m[2]);
      // An empty side starts at 0; its first line would be 1.
      if (a === 0) a = 1;
      if (b === 0) b = 1;
      hunk = { header: line, lines: [] };
      out.hunks.push(hunk);
      continue;
    }
    if (!hunk) continue;
    const text = line.slice(1);
    if (line.startsWith("+")) {
      hunk.lines.push({ kind: "add", text, new: b++ });
      out.added++;
    } else if (line.startsWith("-")) {
      hunk.lines.push({ kind: "del", text, old: a++ });
      out.removed++;
    } else if (line.startsWith("\\")) {
      continue;
    } else {
      hunk.lines.push({ kind: "context", text, old: a++, new: b++ });
    }
  }
  return out;
}

// span is the moments, in RFC 3339, between which the days from and to lie,
// both included, in the browser's time zone. An empty day is no bound.
export function span(from: string | undefined, to: string | undefined): { from?: string; to?: string } {
  return { from: start(from, 0), to: start(to, 1) };
}

function start(day: string | undefined, plus: number): string | undefined {
  const m = /^(\d{4})-(\d{2})-(\d{2})$/.exec(day ?? "");
  if (!m) return undefined;
  const d = new Date(Number(m[1]), Number(m[2]) - 1, Number(m[3]) + plus);
  return Number.isNaN(d.getTime()) ? undefined : d.toISOString();
}

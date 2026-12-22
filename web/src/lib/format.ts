// Dates follow the console's language, which may not be the browser's. In
// the browser's own language its region is kept, as in en-GB.
let locale: string | undefined;

export function formatIn(lng: string, browser = globalThis.navigator?.language ?? "") {
  locale = browser.split("-")[0] === lng.split("-")[0] ? browser : lng;
}

export function time(v: string | undefined): string {
  if (!v) return "—";
  const d = new Date(v);
  return Number.isNaN(d.getTime()) ? v : d.toLocaleString(locale);
}

export function relative(v: string | undefined, now = Date.now()): string {
  if (!v) return "—";
  const s = Math.round((new Date(v).getTime() - now) / 1000);
  const abs = Math.abs(s);
  const fmt = new Intl.RelativeTimeFormat(locale, { numeric: "auto" });
  if (abs < 60) return fmt.format(s, "second");
  if (abs < 3600) return fmt.format(Math.round(s / 60), "minute");
  if (abs < 86400) return fmt.format(Math.round(s / 3600), "hour");
  return fmt.format(Math.round(s / 86400), "day");
}

// when writes a moment briefly: the time today, else the date and time,
// with the year only when it differs.
export function when(v: string | undefined, now = new Date()): string {
  if (!v) return "—";
  const d = new Date(v);
  if (Number.isNaN(d.getTime())) return v;
  const sameDay = d.toDateString() === now.toDateString();
  if (sameDay) return d.toLocaleTimeString(locale, { hour: "2-digit", minute: "2-digit", second: "2-digit" });
  return d.toLocaleString(locale, {
    month: "short",
    day: "numeric",
    hour: "2-digit",
    minute: "2-digit",
    ...(d.getFullYear() === now.getFullYear() ? {} : { year: "numeric" }),
  });
}

// shortSHA writes a digest's first twelve characters, as git does a hash.
export function shortSHA(sha: string | undefined): string {
  return sha ? sha.slice(0, 12) : "—";
}

export { formatIn, relative, time, when } from "@luminyra/console/lib/format";

// shortSHA writes a digest's first twelve characters, as git does a hash.
export function shortSHA(sha: string | undefined): string {
  return sha ? sha.slice(0, 12) : "—";
}

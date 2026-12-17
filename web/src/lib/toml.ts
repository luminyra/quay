import { parse, stringify, TomlDate } from "smol-toml";

import { isObj, type Obj } from "./spec.ts";

// specToTOML writes a spec as a TOML table, name first, the way the
// control plane's documents read.
export function specToTOML(spec: Obj): string {
  const { name, ...rest } = spec;
  return stringify(name === undefined ? rest : { name, ...rest });
}

// tomlToSpec reads a spec typed as TOML. Dates become RFC 3339 strings,
// as the API carries them.
export function tomlToSpec(text: string): Obj {
  return plain(parse(text)) as Obj;
}

function plain(v: unknown): unknown {
  if (v instanceof TomlDate || v instanceof Date) return v.toISOString();
  if (Array.isArray(v)) return v.map(plain);
  if (isObj(v)) return Object.fromEntries(Object.entries(v).map(([k, x]) => [k, plain(x)]));
  return v;
}

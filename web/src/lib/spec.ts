// Helpers for editing a resource's spec, a JSON object whose keys are
// quay's TOML configuration keys. A form edits some of its keys and must
// keep every other key it does not know, so a form's values are applied as
// a patch over the spec it was opened with.

export type Obj = Record<string, unknown>;

export function isObj(v: unknown): v is Obj {
  return typeof v === "object" && v !== null && !Array.isArray(v) && !(v instanceof Date);
}

// empty values are left out of a spec: TOML has no null, and an empty
// string, list or table says nothing.
export function isEmpty(v: unknown): boolean {
  if (v === undefined || v === null || v === "") return true;
  if (Array.isArray(v)) return v.length === 0;
  if (isObj(v)) return Object.keys(v).length === 0;
  return false;
}

export function get(spec: Obj | undefined, path: string): unknown {
  let v: unknown = spec;
  for (const k of path.split(".")) {
    if (!isObj(v)) return undefined;
    v = v[k];
  }
  return v;
}

export function str(spec: Obj | undefined, path: string): string {
  const v = get(spec, path);
  return typeof v === "string" || typeof v === "number" ? String(v) : "";
}

export function strs(spec: Obj | undefined, path: string): string[] {
  const v = get(spec, path);
  return Array.isArray(v) ? v.map(String) : [];
}

export function objs(spec: Obj | undefined, path: string): Obj[] {
  const v = get(spec, path);
  return Array.isArray(v) ? v.filter(isObj) : [];
}

// applyPatch returns a copy of spec with each path of patch set to its
// value, or removed when the value is empty; a table left empty by a
// removal goes too.
export function applyPatch(spec: Obj, patch: Record<string, unknown>): Obj {
  const out = structuredClone(spec);
  for (const [path, value] of Object.entries(patch)) {
    const keys = path.split(".");
    const last = keys.pop()!;
    const chain: Obj[] = [out];
    let at = out;
    for (const k of keys) {
      if (!isObj(at[k])) {
        if (isEmpty(value)) break;
        at[k] = {};
      }
      at = at[k] as Obj;
      chain.push(at);
    }
    if (chain.length !== keys.length + 1) continue;
    if (isEmpty(value)) {
      delete at[last];
      for (let i = keys.length - 1; i >= 0; i--) {
        if (isEmpty(chain[i + 1])) delete chain[i][keys[i]];
        else break;
      }
    } else {
      at[last] = value;
    }
  }
  return out;
}

// compact drops a table's empty values, so a form row's blank fields are
// left out rather than written as "".
export function compact(o: Obj): Obj {
  return Object.fromEntries(Object.entries(o).filter(([, v]) => !isEmpty(v)));
}

// mergeRows turns a form's rows back into a list of tables, each keeping
// the keys the form does not show from the table it was opened with: the
// one with the same value of key.
export function mergeRows(before: Obj[], rows: Obj[], key: string): Obj[] {
  return rows.map((row) => {
    const was = before.find((b) => b[key] !== undefined && b[key] === row[key]) ?? {};
    const merged: Obj = { ...was };
    for (const [k, v] of Object.entries(row)) {
      if (isEmpty(v)) delete merged[k];
      else merged[k] = v;
    }
    return merged;
  });
}

// splitList reads a list typed in one box, by commas, spaces or lines.
export function splitList(text: string): string[] {
  return text
    .split(/[\s,]+/)
    .map((s) => s.trim())
    .filter(Boolean);
}

export function joinList(list: string[]): string {
  return list.join(", ");
}

// num reads a number typed in a box; blank is no number.
export function num(text: string): number | undefined {
  if (text.trim() === "") return undefined;
  const n = Number(text);
  return Number.isFinite(n) ? n : undefined;
}

// A Go duration, as quay's durations are written: 5s, 1m30s, 250ms.
export const durationPattern = /^([0-9]+(\.[0-9]+)?(ns|us|µs|ms|s|m|h))+$/;

// A secret written as a reference to the gateway's environment.
export const referencePattern = /^\$\{[A-Za-z_][A-Za-z0-9_]*\}$/;

// A resource's name, as the control plane takes it.
export const namePattern = /^[a-z0-9]([a-z0-9._-]*[a-z0-9])?$/;

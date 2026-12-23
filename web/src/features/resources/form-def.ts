import type { TFunction } from "i18next";
import type { ComponentType } from "react";
import type { Control, FieldValues, UseFormReturn } from "react-hook-form";
import type { z } from "zod";

import type { Item } from "@/lib/api";
import type { Obj } from "@/lib/spec";

// FormProps are what an editor's fields get: the form, the draft's other
// resources (to pick clusters and providers from), whether the resource is
// new, and the spec it was opened with.
export interface FormProps<V extends FieldValues> {
  form: UseFormReturn<V>;
  control: Control<V>;
  others: Item[];
  creating: boolean;
  spec: Obj;
}

// FormDef is the form of one kind of resource: its fields, how a spec
// fills them and how they patch the spec back, keeping every key they do
// not show, and which field a problem in a spec path belongs to.
export interface FormDef<V extends FieldValues> {
  schema: (t: TFunction) => z.ZodType<V, V>;
  values: (spec: Obj) => V;
  patch: (values: V, spec: Obj) => Record<string, unknown>;
  fields: Record<string, keyof V & string>;
  Fields: ComponentType<FormProps<V>>;
  // Preview draws what the form says, as it is filled in. edit moves to the
  // section of the form with this title.
  Preview?: ComponentType<{ spec: Obj; others: Item[]; edit?: (section: string) => void }>;
  // start is the spec a new one begins with, of what the address asks for.
  start?: (asked: Asking) => Obj;
}

// Asking is what a link to the editor of a new resource already knows.
export interface Asking {
  host?: string;
  path?: string;
  cluster?: string;
}

// fieldOf finds the form field of a problem's spec path: the longest of
// the def's paths that the problem's path starts with.
export function fieldOf(fields: Record<string, string>, path: string | undefined): string | undefined {
  if (!path) return undefined;
  let best = "";
  for (const p of Object.keys(fields)) {
    if ((path === p || path.startsWith(`${p}.`) || path.startsWith(`${p}[`)) && p.length > best.length) best = p;
  }
  return best ? fields[best] : undefined;
}

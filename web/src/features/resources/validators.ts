import type { TFunction } from "i18next";
import { z } from "zod";

import { durationPattern, namePattern, num, referencePattern } from "@/lib/spec";

// The checks the editors make before sending, in the user's language;
// the control plane checks the rest and says what it finds.

export const nameField = (t: TFunction) =>
  z
    .string()
    .trim()
    .min(1, t("form.required"))
    .max(128)
    .regex(namePattern, t("form.name"));

export const duration = (t: TFunction) =>
  z
    .string()
    .trim()
    .refine((v) => v === "" || durationPattern.test(v), t("form.duration"));

export const number = (t: TFunction) =>
  z
    .string()
    .trim()
    .refine((v) => v === "" || (num(v) !== undefined && num(v)! >= 0), t("form.number"));

export const reference = (t: TFunction) =>
  z
    .string()
    .trim()
    .refine((v) => v === "" || referencePattern.test(v), t("form.reference"));

export const listText = z.string();

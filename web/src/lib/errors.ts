import type { Problem } from "@/lib/api";

// domain is the domain of the reasons of quay's own errors.
const domain = "quay.luminyra.dev";
const errorInfo = "type.googleapis.com/google.rpc.ErrorInfo";
const configurationProblems = `${domain}/ConfigurationProblems`;

// Answer is what the control plane's problem details say: the reason, which
// is fixed, with the values it is about, the text for people, in English, and
// for a rejected configuration what is wrong with it.
export interface Answer {
  reason?: string;
  about: Record<string, string>;
  detail?: string;
  problems: Problem[];
}

interface Detail {
  "@type"?: string;
  domain?: string;
  reason?: string;
  metadata?: Record<string, string>;
  problems?: Problem[];
}

// readAnswer reads the body of a failed request. Something in between, such
// as a gateway, answers with problem details too, whose reasons are its own:
// then there is only the detail. Of anything else there is nothing to show.
export function readAnswer(text: string): Answer {
  const answer: Answer = { about: {}, problems: [] };
  let body: { detail?: unknown; code?: unknown; status?: unknown; details?: unknown };
  try {
    body = JSON.parse(text) ?? {};
  } catch {
    return answer;
  }
  if (typeof body.detail === "string" && body.detail) answer.detail = body.detail;
  const details = (Array.isArray(body.details) ? body.details : []) as (Detail | null)[];
  const info = details.find((d) => d?.["@type"] === errorInfo && d.domain === domain);
  if (info?.reason) {
    answer.reason = info.reason;
    answer.about = info.metadata ?? {};
  } else if (body.code === "INTERNAL" && body.status === 500) {
    // A failure of its own has no reason beyond that.
    answer.reason = "INTERNAL";
  }
  const problems = details.find((d) => d?.["@type"] === configurationProblems)?.problems;
  if (Array.isArray(problems)) answer.problems = problems;
  return answer;
}

// The words of a reason, and of the roles and kinds in it, have keys that are
// known only once it comes; locales.test.ts and quay's own tests check them.
export interface Words {
  has: (key: string) => boolean;
  say: (key: string, values: Record<string, string>) => string;
}

// inWords says why a request failed in the console's language, or as the
// control plane put it when the console has no words for the reason.
export function inWords({ reason, about, detail }: Answer, fallback: string, { has, say }: Words): string {
  const key = `errors.${reason}`;
  if (!reason || !has(key)) return detail || fallback;
  // A role's name in ward is as the control plane is configured; this is what
  // it is by default.
  const example = `quay.${about.required}`;
  const named = (group: string, value = "") => (has(`${group}.${value}`) ? say(`${group}.${value}`, {}) : value);
  return say(key, { ...about, example, kind: named("kinds", about.kind), required: named("roles", about.required), role: named("roles", about.role) });
}

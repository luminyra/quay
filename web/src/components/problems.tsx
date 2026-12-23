import { Alert, AlertDescription, AlertTitle } from "@luminyra/console/ui/alert";
import { Link } from "@tanstack/react-router";
import { CircleAlert } from "lucide-react";
import { useTranslation } from "react-i18next";

import type { Problem } from "@/lib/api";
import { kindPath } from "@/lib/kinds";

// Problems lists what the control plane finds wrong with the
// configuration: each problem with the resource and field it is in, the
// resource linking to its page unless the list is the resource's own.
export function Problems({ problems, title, own }: { problems: Problem[]; title?: string; own?: boolean }) {
  const { t } = useTranslation();
  if (problems.length === 0) return null;
  return (
    <Alert variant="destructive">
      <CircleAlert />
      <AlertTitle>{title ?? t("problems.title", { count: problems.length })}</AlertTitle>
      <AlertDescription>
        <ul className="mt-1 flex list-none flex-col gap-1.5">
          {problems.map((p, i) => (
            <li key={i} className="break-words">
              {p.kind && p.name && !own && (
                <>
                  <Link to={`${kindPath[p.kind]}/$name`} params={{ name: p.name }} className="font-medium underline underline-offset-2">
                    {t(`kinds.${p.kind}`)} {p.name}
                  </Link>
                  {": "}
                </>
              )}
              {p.field && <code className="mr-1 rounded bg-destructive/10 px-1 font-mono text-[12px]">{p.field}</code>}
              <span>{p.message}</span>
            </li>
          ))}
        </ul>
      </AlertDescription>
    </Alert>
  );
}

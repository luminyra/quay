import { Link } from "@tanstack/react-router";
import { useTranslation } from "react-i18next";

import { Button } from "@/components/ui/button";
import { Empty, EmptyContent, EmptyDescription, EmptyHeader, EmptyTitle } from "@/components/ui/empty";

export function NotFound() {
  const { t } = useTranslation();
  return (
    <Empty className="mt-16">
      <title>{`${t("notFound.title")} · quay`}</title>
      <EmptyHeader>
        <EmptyTitle className="ticket mb-3 grid h-20 w-48 place-items-center overflow-hidden rounded-xl bg-ticket pr-14 text-4xl font-semibold [--notch:7px] [--stub:8.5rem]"><h1>404</h1></EmptyTitle>
        <EmptyDescription>{t("notFound.description")}</EmptyDescription>
      </EmptyHeader>
      <EmptyContent>
        <Button nativeButton={false} render={<Link to="/" />}>
          {t("notFound.home")}
        </Button>
      </EmptyContent>
    </Empty>
  );
}

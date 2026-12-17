import { Check, Copy } from "lucide-react";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";

import { Button } from "@/components/ui/button";

export function CopyButton({ value }: { value: string }) {
  const { t } = useTranslation();
  const [done, setDone] = useState(false);
  return (
    <Button
      variant="outline"
      size="sm"
      onClick={async () => {
        try {
          await navigator.clipboard.writeText(value);
          setDone(true);
          toast.success(t("common.copiedToClipboard"));
          setTimeout(() => setDone(false), 1500);
        } catch {
          toast.error(t("common.copyRefused"));
        }
      }}
    >
      {done ? <Check /> : <Copy />}
      {done ? t("common.copied") : t("common.copy")}
    </Button>
  );
}

import { UserMenu } from "@luminyra/console/user-menu";
import { useTranslation } from "react-i18next";

import { useSession } from "@/context/session";

// NavUser is the header's user menu: who is signed in, as what, and how.
export function NavUser() {
  const { t } = useTranslation();
  const { me, config, signOut } = useSession();
  const role = t(`roles.${me.role}`);
  return <UserMenu who={{ name: me.name.replace(/^key:/, ""), line: role, details: [t(me.via === "ward" ? "nav.viaWard" : "nav.viaKey", { role }), new URL(config.server).host] }} onSignOut={signOut} />;
}

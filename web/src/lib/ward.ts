import type { Callback } from "@luminyra/console/lib/oidc";
import { endSession, finishSignIn, renewSession, startSignIn, type WardProvider, type WardTokens } from "@luminyra/console/lib/ward";

export { callback, type WardProvider, type WardTokens } from "@luminyra/console/lib/ward";

// Signing in at ward, by the flow of @luminyra/console. The context keeps the
// session it gives.

const pendingKey = "quay.oidc";

// signIn sends the browser to ward.
export async function signIn(p: WardProvider): Promise<void> {
  window.location.assign(await startSignIn(pendingKey, p));
}

// finish trades the code of a callback for tokens.
export const finish = (cb: Callback): Promise<WardTokens> => finishSignIn(pendingKey, cb);

// refresh trades the refresh token for fresh tokens.
export const refresh = (t: WardTokens): Promise<WardTokens> => renewSession(t);

// signOutURL is where to send the browser to sign out of ward, if ward says.
export const signOutURL = endSession;

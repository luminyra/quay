import { lookParams } from "@luminyra/console/lib/look";
import { authorizeURL, type Callback, challenge, checkDiscovery, checkIDToken, type Discovery, discoveryURL, endSessionURL, parseCallback, randomToken, redirectURI, tokenRequest, tokensFrom, type Tokens } from "@luminyra/console/lib/oidc";

// Signing in at ward in the browser: the console sends the browser to
// ward's authorization endpoint and, back at the redirect URI with a code,
// trades it at the token endpoint for tokens, which stay in
// sessionStorage for the tab's life.

export interface WardProvider {
  issuer: string;
  client_id: string;
}

// WardTokens are a signed-in ward session: the tokens and the provider
// they came from, to refresh them and sign out.
export type WardTokens = Tokens & WardProvider;

const pendingKey = "quay.oidc";

// Pending is what the console remembers across the trip to ward.
interface Pending extends WardProvider {
  state: string;
  nonce: string;
  verifier: string;
  redirect_uri: string;
  // back is the page, the URL's hash, to return to.
  back: string;
}

const discoveries = new Map<string, Promise<Discovery>>();

export function discover(issuer: string): Promise<Discovery> {
  let d = discoveries.get(issuer);
  if (!d) {
    d = fetch(discoveryURL(issuer), { credentials: "omit" })
      .then((res) => {
        if (!res.ok) throw new Error(`ward's discovery document: ${res.status} ${res.statusText}`);
        return res.json();
      })
      .then((doc) => checkDiscovery(doc, issuer));
    d.catch(() => discoveries.delete(issuer));
    discoveries.set(issuer, d);
  }
  return d;
}

// signIn sends the browser to ward.
export async function signIn(p: WardProvider): Promise<void> {
  const d = await discover(p.issuer);
  const pending: Pending = { ...p, state: randomToken(), nonce: randomToken(), verifier: randomToken(), redirect_uri: redirectURI(window.location), back: window.location.hash };
  sessionStorage.setItem(pendingKey, JSON.stringify(pending));
  window.location.assign(authorizeURL(d, { clientID: p.client_id, redirectURI: pending.redirect_uri, state: pending.state, nonce: pending.nonce, challenge: await challenge(pending.verifier), look: lookParams() }));
}

// callback is the query ward sent the browser back with, if this page
// load is one.
export function callback(): Callback | null {
  return parseCallback(window.location.search);
}

// finish trades the code of a callback for tokens, after checking that it
// answers the sign-in this tab started, and takes the code out of the
// address bar.
export async function finish(cb: Callback): Promise<WardTokens> {
  const saved = sessionStorage.getItem(pendingKey);
  sessionStorage.removeItem(pendingKey);
  const pending: Pending | null = saved ? JSON.parse(saved) : null;
  window.history.replaceState(null, "", (pending?.redirect_uri ?? redirectURI(window.location)) + (pending?.back ?? ""));
  if ("error" in cb) throw new Error(cb.description ? `${cb.error}: ${cb.description}` : cb.error);
  if (!pending || cb.state !== pending.state) throw new Error("This sign-in was not started in this tab, or has been used already. Sign in again.");
  const d = await discover(pending.issuer);
  const tokens = await token(d, tokenRequest({ clientID: pending.client_id, code: cb.code, redirectURI: pending.redirect_uri, verifier: pending.verifier }));
  if (!tokens.id_token) throw new Error("ward sent no ID token");
  checkIDToken(tokens.id_token, { issuer: pending.issuer, clientID: pending.client_id, nonce: pending.nonce, now: Date.now() });
  return { ...tokens, issuer: pending.issuer, client_id: pending.client_id };
}

// refresh trades the refresh token for fresh tokens; ward rotates it.
export async function refresh(t: WardTokens): Promise<WardTokens> {
  if (!t.refresh_token) throw new Error("the session has no refresh token; sign in again");
  const d = await discover(t.issuer);
  const next = await token(d, tokenRequest({ clientID: t.client_id, refreshToken: t.refresh_token }), t);
  return { ...next, issuer: t.issuer, client_id: t.client_id };
}

async function token(d: Discovery, body: URLSearchParams, earlier?: Tokens): Promise<Tokens> {
  const res = await fetch(d.token_endpoint, { method: "POST", credentials: "omit", headers: { "Content-Type": "application/x-www-form-urlencoded" }, body });
  const json = await res.json().catch(() => ({}));
  if (!res.ok) throw new Error(json.error_description || json.error || `ward's token endpoint: ${res.status}`);
  return tokensFrom(json, Date.now(), earlier);
}

// signOutURL is where to send the browser to sign out of ward, if ward
// says.
export async function signOutURL(t: WardTokens): Promise<string | null> {
  try {
    return endSessionURL(await discover(t.issuer), { clientID: t.client_id, idToken: t.id_token, redirectURI: redirectURI(window.location), look: lookParams() });
  } catch {
    return null;
  }
}

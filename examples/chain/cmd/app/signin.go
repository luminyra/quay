package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/luminyra/seal"
	ward "github.com/luminyra/ward/sdk"
)

// login is a sign-in between /auth/login and /auth/callback.
type login struct{ verifier, nonce, cookie string }

func token() string { return base64.RawURLEncoding.EncodeToString([]byte(rand.Text())) }

// login sends the browser to ward's login page.
func (a *app) login(w http.ResponseWriter, r *http.Request) {
	state, l := token(), login{verifier: token() + token(), nonce: token(), cookie: token()}
	a.mu.Lock()
	a.logins[state] = l
	a.mu.Unlock()
	http.SetCookie(w, &http.Cookie{Name: "scribe_login", Value: l.cookie, Path: "/auth", HttpOnly: true, SameSite: http.SameSiteLaxMode, MaxAge: 600})
	sum := sha256.Sum256([]byte(l.verifier))
	q := url.Values{"response_type": {"code"}, "client_id": {a.appID}, "redirect_uri": {a.self + "/auth/callback"},
		"scope": {"openid email profile"}, "state": {state}, "nonce": {l.nonce},
		"code_challenge": {base64.RawURLEncoding.EncodeToString(sum[:])}, "code_challenge_method": {"S256"}}
	http.Redirect(w, r, a.ward+"/oauth2/authorize?"+q.Encode(), http.StatusFound)
}

type tokens struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	IDToken      string `json:"id_token"`
	ExpiresIn    int    `json:"expires_in"`
	Error        string `json:"error,omitempty"`
}

// token asks ward's token endpoint, as the app, a confidential client.
func (a *app) token(ctx context.Context, form url.Values) (tokens, int, error) {
	req, _ := http.NewRequestWithContext(ctx, "POST", a.ward+"/oauth2/token", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.SetBasicAuth(a.appID, a.secret)
	resp, err := a.http.Do(req)
	if err != nil {
		return tokens{}, 502, err
	}
	defer resp.Body.Close()
	var t tokens
	err = json.NewDecoder(resp.Body).Decode(&t)
	return t, resp.StatusCode, err
}

// callback trades the code and hands the tokens to the client, as an app
// whose client is a program keeps them there.
func (a *app) callback(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	a.mu.Lock()
	l, ok := a.logins[q.Get("state")]
	delete(a.logins, q.Get("state"))
	a.mu.Unlock()
	cookie, err := r.Cookie("scribe_login")
	if !ok || err != nil || cookie.Value != l.cookie {
		refuse(w, 400, "bad_state")
		return
	}
	t, status, err := a.token(r.Context(), url.Values{"grant_type": {"authorization_code"}, "code": {q.Get("code")},
		"redirect_uri": {a.self + "/auth/callback"}, "code_verifier": {l.verifier}})
	if err != nil || status != 200 {
		reply(w, 502, map[string]string{"error": "sign_in_failed", "reason": t.Error})
		return
	}
	v, err := seal.NewVerifier(seal.VerifierConfig{Issuer: a.ward, Audience: []string{a.appID}, Keys: seal.OIDC(a.ward, seal.JWKSConfig{AllowHTTP: true})})
	if err != nil {
		refuse(w, 500, "internal")
		return
	}
	claims, err := v.Verify(r.Context(), t.IDToken)
	var nonce string
	if err == nil {
		json.Unmarshal(claims.Raw["nonce"], &nonce)
	}
	if err != nil || nonce != l.nonce {
		refuse(w, 502, "bad_id_token")
		return
	}
	reply(w, 200, t)
}

func (a *app) refresh(w http.ResponseWriter, r *http.Request) {
	var in struct {
		RefreshToken string `json:"refresh_token"`
	}
	json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&in)
	t, status, err := a.token(r.Context(), url.Values{"grant_type": {"refresh_token"}, "refresh_token": {in.RefreshToken}})
	if err != nil {
		refuse(w, 502, "sign_in_failed")
		return
	}
	reply(w, status, t)
}

// identify gives the backend an identity of its own at ward: a machine,
// enrolled once with the code that the deployment got, whose key stays here.
// It has one for each thing it may do at weir: billing, with the role
// weir.usage.read, reads what the app's requests cost, and keys, with
// weir.admin, makes its users keys.
func (a *app) identify(ctx context.Context, name, code string) (*ward.MachineTokens, error) {
	idFile, keyFile := filepath.Join(a.dir, name+".id"), filepath.Join(a.dir, name+".pem")
	id, err := os.ReadFile(idFile)
	if errors.Is(err, os.ErrNotExist) {
		key, _, err := ward.GenerateMachineKey()
		if err != nil {
			return nil, err
		}
		pem, err := ward.MarshalMachineKey(key)
		if err != nil {
			return nil, err
		}
		if err := os.WriteFile(keyFile, pem, 0o600); err != nil {
			return nil, err
		}
		enrolled, err := ward.EnrollMachine(ctx, nil, a.ward, code, key, "scribe-"+name)
		if err != nil {
			return nil, err
		}
		id = []byte(enrolled.MachineID)
		if err := os.WriteFile(idFile, id, 0o600); err != nil {
			return nil, err
		}
	} else if err != nil {
		return nil, err
	}
	pem, err := os.ReadFile(keyFile)
	if err != nil {
		return nil, err
	}
	key, err := ward.ParseMachineKey(pem)
	if err != nil {
		return nil, err
	}
	return ward.NewMachineTokens(ward.MachineConfig{Issuer: a.ward, MachineID: string(id), Key: key})
}

// weir calls weir's API with a bearer token and decodes its answer.
func (a *app) weir(ctx context.Context, method, path, bearer string, in, out any) error {
	var body io.Reader
	if in != nil {
		b, _ := json.Marshal(in)
		body = bytes.NewReader(b)
	}
	req, _ := http.NewRequestWithContext(ctx, method, a.models+path, body)
	req.Header.Set("Authorization", bearer)
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := a.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode/100 != 2 {
		return &weirError{resp.StatusCode, string(b)}
	}
	return json.Unmarshal(b, out)
}

// weirError is an answer of weir's that is no success.
type weirError struct {
	status int
	body   string
}

func (e *weirError) Error() string { return fmt.Sprintf("weir: %d %s", e.status, e.body) }

// modelKey returns the caller's own weir key, making it at first: weir
// makes the member of a ward user when they first call it, so the app calls
// it with their token, then makes the member a key in its application and
// project, for usage to be told apart. That takes weir.admin, which the
// identity that reads costs does not have.
func (a *app) modelKey(ctx context.Context, who ward.Identity, bearer string) (string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if k := a.keys[who.UserID]; k != "" {
		return k, nil
	}
	var me struct {
		Member struct {
			ID string `json:"id"`
		} `json:"member"`
	}
	if err := a.weir(ctx, "GET", "/weir/v1/me", bearer, nil, &me); err != nil {
		return "", err
	}
	t, err := a.provisioner.Token(ctx)
	if err != nil {
		return "", err
	}
	var made struct {
		Key string `json:"key"`
	}
	if err := a.weir(ctx, "POST", "/weir/v1/admin/keys", "Bearer "+t, map[string]any{
		"member": me.Member.ID, "application": "scribe", "project": "scribe-prod", "name": "scribe"}, &made); err != nil {
		return "", err
	}
	a.keys[who.UserID] = made.Key
	b, _ := json.Marshal(a.keys)
	return made.Key, os.WriteFile(filepath.Join(a.dir, "keys.json"), b, 0o600)
}

func (a *app) loadKeys() error {
	b, err := os.ReadFile(filepath.Join(a.dir, "keys.json"))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	return json.Unmarshal(b, &a.keys)
}

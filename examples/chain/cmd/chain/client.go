package main

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"
)

// answer is an HTTP answer, read whole.
type answer struct {
	status int
	header http.Header
	body   []byte
}

func (a answer) String() string {
	b := string(a.body)
	if len(b) > 300 {
		b = b[:300] + "…"
	}
	return fmt.Sprintf("%d %s", a.status, b)
}

// get reads a member of the JSON answer by its path; nil without one.
func (a answer) get(path ...string) any {
	var v any
	if json.Unmarshal(a.body, &v) != nil {
		return nil
	}
	for _, p := range path {
		m, _ := v.(map[string]any)
		v = m[p]
	}
	return v
}

func (a answer) str(path ...string) string { s, _ := a.get(path...).(string); return s }

// num reads a number, which protobuf's JSON writes as text for an int64.
func (a answer) num(path ...string) int64 { return number(a.get(path...)) }

func number(v any) int64 {
	switch v := v.(type) {
	case float64:
		return int64(v)
	case string:
		var n int64
		fmt.Sscan(v, &n)
		return n
	}
	return 0
}

// The names under .localhost are this machine, for curl and browsers too.
var transport = &http.Transport{
	MaxIdleConnsPerHost: 32,
	DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
		if host, port, err := net.SplitHostPort(addr); err == nil && strings.HasSuffix(host, ".localhost") {
			addr = "127.0.0.1:" + port
		}
		return (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, network, addr)
	},
}

var client = &http.Client{Transport: transport, Timeout: 60 * time.Second,
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

// call sends a request; in is JSON, or a url.Values form, or a []byte.
func call(ctx context.Context, method, url string, headers map[string]string, in any) (answer, error) {
	req, err := newRequest(ctx, method, url, headers, in)
	if err != nil {
		return answer{}, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return answer{}, err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	return answer{resp.StatusCode, resp.Header, b}, err
}

func newRequest(ctx context.Context, method, target string, headers map[string]string, in any) (*http.Request, error) {
	var body io.Reader
	kind := "application/json"
	switch v := in.(type) {
	case nil:
	case []byte:
		body = bytes.NewReader(v)
	case url.Values:
		body, kind = strings.NewReader(v.Encode()), "application/x-www-form-urlencoded"
	default:
		b, err := json.Marshal(v)
		if err != nil {
			return nil, err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, target, body)
	if err != nil {
		return nil, err
	}
	if in != nil {
		req.Header.Set("Content-Type", kind)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	return req, nil
}

// must is call, whose status must be want.
func must(ctx context.Context, want int, method, url string, headers map[string]string, in any) (answer, error) {
	a, err := call(ctx, method, url, headers, in)
	if err == nil && a.status != want {
		err = fmt.Errorf("%s %s: %s, not %d", method, url, a, want)
	}
	return a, err
}

func bearer(token string) map[string]string {
	return map[string]string{"Authorization": "Bearer " + token}
}

// browser is what a person signs in with: cookies, redirects and forms. It
// sends cookies by host, as browsers do on localhost, Secure ones too.
type browser struct {
	cookies map[string]map[string]string
	lang    string
	trail   []string // the URLs it was sent through
}

func (b *browser) do(ctx context.Context, method, target string, form url.Values) (answer, string, error) {
	for range 10 {
		var in any
		if form != nil {
			in = form
		}
		req, err := newRequest(ctx, method, target, map[string]string{"Accept": "text/html", "Accept-Language": cmp.Or(b.lang, "en")}, in)
		if err != nil {
			return answer{}, target, err
		}
		if form != nil {
			req.Header.Set("Origin", req.URL.Scheme+"://"+req.URL.Host)
		}
		for k, v := range b.cookies[req.URL.Host] {
			req.AddCookie(&http.Cookie{Name: k, Value: v})
		}
		b.trail = append(b.trail, target)
		resp, err := client.Do(req)
		if err != nil {
			return answer{}, target, err
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if b.cookies == nil {
			b.cookies = map[string]map[string]string{}
		}
		for _, c := range resp.Cookies() {
			if b.cookies[req.URL.Host] == nil {
				b.cookies[req.URL.Host] = map[string]string{}
			}
			if c.MaxAge < 0 {
				delete(b.cookies[req.URL.Host], c.Name)
			} else {
				b.cookies[req.URL.Host][c.Name] = c.Value
			}
		}
		a := answer{resp.StatusCode, resp.Header, body}
		loc := resp.Header.Get("Location")
		if resp.StatusCode/100 != 3 || loc == "" {
			return a, target, nil
		}
		next, err := req.URL.Parse(loc)
		if err != nil {
			return a, target, err
		}
		method, target, form = "GET", next.String(), nil
	}
	return answer{}, target, errors.New("too many redirects")
}

var formAction = regexp.MustCompile(`<form method="post" action="([^"]*)" id="main"`)

// submit fills in the page's main form.
func (b *browser) submit(ctx context.Context, page answer, at string, values url.Values) (answer, string, error) {
	m := formAction.FindSubmatch(page.body)
	if m == nil {
		return answer{}, at, fmt.Errorf("no form on %s: %s", at, page)
	}
	u, err := url.Parse(at)
	if err != nil {
		return answer{}, at, err
	}
	if u, err = u.Parse(html.UnescapeString(string(m[1]))); err != nil {
		return answer{}, at, err
	}
	return b.do(ctx, "POST", u.String(), values)
}

// user is a person of the example app.
type user struct {
	email, password, lang string
	id                    string
	mu                    sync.Mutex
	access, refresh, idt  string
	expires               time.Time
	b                     *browser
	again                 func() (string, error) // signs in anew, without a refresh token
}

// token returns an unexpired access token, refreshed through the app.
func (u *user) token(ctx context.Context) (string, error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if time.Until(u.expires) > 10*time.Second {
		return u.access, nil
	}
	if u.again != nil {
		t, err := u.again()
		if err == nil {
			u.access, u.expires = t, time.Now().Add(accessTokenTTL)
		}
		return t, err
	}
	a, err := must(ctx, 200, "POST", appURL+"/auth/refresh", nil, map[string]string{"refresh_token": u.refresh})
	if err != nil {
		return "", err
	}
	u.take(a)
	return u.access, nil
}

func (u *user) take(a answer) {
	u.access, u.refresh = a.str("access_token"), a.str("refresh_token")
	if t := a.str("id_token"); t != "" {
		u.idt = t
	}
	u.expires = time.Now().Add(time.Duration(a.num("expires_in")) * time.Second)
}

// as calls through quay as the user.
func (u *user) as(ctx context.Context, method, url string, in any) (answer, error) {
	t, err := u.token(ctx)
	if err != nil {
		return answer{}, err
	}
	return call(ctx, method, url, bearer(t), in)
}

// signIn signs the user in at ward's login page with the authorization
// code flow, started and finished by the app.
func (u *user) signIn(ctx context.Context) error {
	u.b = &browser{lang: u.lang}
	page, at, err := u.b.do(ctx, "GET", appURL+"/auth/login", nil)
	if err != nil {
		return err
	}
	if !strings.HasPrefix(at, wardIssuer+"/") || page.status != 200 {
		return fmt.Errorf("the app sent the browser to %s: %s", at, page)
	}
	done, at, err := u.b.submit(ctx, page, at, url.Values{"identifier": {u.email}, "password": {u.password}, "action": {"password"}})
	if err != nil {
		return err
	}
	if !strings.HasPrefix(at, appURL+"/auth/callback") || done.status != 200 {
		return fmt.Errorf("ward sent the browser to %s: %s", at, done)
	}
	u.mu.Lock()
	u.take(done)
	u.mu.Unlock()
	return nil
}

// mails lists the subjects and texts Mailpit has for an address, newest
// first.
type mail struct{ Subject, Text string }

func mails(ctx context.Context, to string) ([]mail, error) {
	base := fmt.Sprintf("http://127.0.0.1:%d/api/v1", portMailHTTP)
	a, err := must(ctx, 200, "GET", base+"/search?limit=200&query="+url.QueryEscape("to:"+to), nil, nil)
	if err != nil {
		return nil, err
	}
	var found struct {
		Messages []struct{ ID string } `json:"messages"`
	}
	json.Unmarshal(a.body, &found)
	var list []mail
	for _, m := range found.Messages {
		a, err := must(ctx, 200, "GET", base+"/message/"+m.ID, nil, nil)
		if err != nil {
			return nil, err
		}
		list = append(list, mail{a.str("Subject"), a.str("Text")})
	}
	return list, nil
}

func matching(list []mail, part string) (n int) {
	for _, m := range list {
		if strings.Contains(m.Subject, part) {
			n++
		}
	}
	return n
}

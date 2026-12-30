// Package quay is the Go client for Quay's administrative and node APIs.
// Use a separate client for each control-plane identity.
package quay

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

type Client struct {
	base, token string
	http        http.Client
}

// New accepts an HTTPS endpoint (including a gateway prefix) or HTTP on
// loopback. An empty token only permits discovery via Login.
func New(base, token string, client *http.Client) (*Client, error) {
	u, err := url.Parse(base)
	if err != nil || u.Hostname() == "" || u.User != nil || strings.ContainsAny(base, "?#") ||
		(u.Scheme != "https" && !(u.Scheme == "http" && (u.Hostname() == "localhost" || net.ParseIP(u.Hostname()).IsLoopback()))) {
		return nil, errors.New("quay: expected HTTPS control endpoint or HTTP loopback")
	}
	if strings.ContainsAny(token, " \t\r\n") {
		return nil, errors.New("quay: expected a bare bearer token")
	}
	if client == nil {
		client = &http.Client{Timeout: 90 * time.Second}
	}
	c := &Client{base: strings.TrimRight(base, "/") + "/v1", token: token, http: *client}
	c.http.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return c, nil
}

// Error preserves the HTTP status even for non-JSON gateway failures.
type Error struct {
	Status  int    `json:"-"`
	Code    string `json:"code"`
	Detail  string `json:"detail"`
	Details []struct {
		Type     string            `json:"@type"`
		Reason   string            `json:"reason"`
		Metadata map[string]string `json:"metadata"`
		Problems []Problem         `json:"problems"`
	} `json:"details"`
}

func (e *Error) Error() string {
	return fmt.Sprintf("quay: HTTP %d %s: %s", e.Status, e.Code, e.Detail)
}

func (c *Client) do(ctx context.Context, method, path string, in, out any) error {
	if c.token == "" && path != "/login" {
		return errors.New("quay: missing token")
	}
	var data []byte
	var err error
	ct := "application/json"
	if doc, ok := in.([]byte); ok {
		data = doc
		ct = "application/toml"
	} else if in != nil {
		data, err = json.Marshal(in)
		if err != nil {
			return err
		}
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, bytes.NewReader(data))
	if err != nil {
		return err
	}
	if path != "/login" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	if in != nil {
		req.Header.Set("Content-Type", ct)
	}
	res, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	config, poll := out.(*Config)
	if (res.StatusCode < 200 || res.StatusCode >= 300) && !(poll && res.StatusCode == 304) {
		e := &Error{Status: res.StatusCode}
		_ = json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(e)
		return e
	}
	if poll {
		rev, err := strconv.ParseInt(res.Header.Get("Quay-Revision"), 10, 64)
		if err != nil {
			return fmt.Errorf("quay: invalid Quay-Revision: %w", err)
		}
		config.Revision = rev
		config.ETag = res.Header.Get("ETag")
		config.NotModified = res.StatusCode == 304
		if config.NotModified {
			return nil
		}
		out = &config.Document
	}
	if out == nil {
		return nil
	}
	const maxResponse = 32 << 20
	data, err = io.ReadAll(io.LimitReader(res.Body, maxResponse+1))
	if err != nil {
		return err
	}
	if len(data) > maxResponse {
		return errors.New("quay: response exceeds 32 MiB")
	}
	if doc, ok := out.(*[]byte); ok {
		*doc = data
		return nil
	}
	if !json.Valid(data) || bytes.Equal(bytes.TrimSpace(data), []byte("null")) {
		return errors.New("quay: expected a JSON response")
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.UseNumber()
	return d.Decode(out)
}

func call[T any](ctx context.Context, c *Client, method, path string, in any) (T, error) {
	var v T
	err := c.do(ctx, method, path, in, &v)
	return v, err
}

func segment(name string) (string, error) {
	if name == "" || name == "." || name == ".." || strings.ContainsAny(name, "/\\") {
		return "", errors.New("quay: invalid path segment")
	}
	return url.PathEscape(name), nil
}

func number(n int64) string { return strconv.FormatInt(n, 10) }

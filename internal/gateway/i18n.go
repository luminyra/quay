package gateway

import (
	"context"
	"embed"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"strings"

	"github.com/luminyra/codec/yaml"
	"github.com/luminyra/glot"
	"github.com/luminyra/quay/internal/config"
	"github.com/luminyra/trans"
)

// locales holds the messages of quay's own errors, under "quay/", and of
// lane's, under "lane/". The messages of transports and validation are
// glot's built-ins.
//
//go:embed locales/*.json
var locales embed.FS

// message is an error that quay reports itself: the key of its translations
// and the English text, which is used when they have none.
type message struct{ key, text string }

var (
	msgRateLimited     = newMessage("quay/RATE_LIMITED", "too many requests")
	msgCircuitOpen     = newMessage("quay/CIRCUIT_OPEN", "the upstream is failing; retry later")
	msgAuthUnavailable = newMessage("quay/AUTHORIZATION_UNAVAILABLE", "the request cannot be authorized now; retry")
	msgTooManyAtOnce   = newMessage("quay/TOO_MANY_AT_ONCE", "too many requests in progress")
	msgBodyUnsent      = newMessage("quay/BODY_UNSENT", "the request body did not arrive")
	msgOverloaded      = newMessage("quay/OVERLOADED", "the gateway is overloaded")
	msgMethodNotServed = newMessage("quay/METHOD_NOT_SERVED", "the route does not serve this gRPC method")
	msgNotReady        = newMessage("quay/NOT_READY", "the service's descriptors are not loaded yet")
	msgUncheckable     = newMessage("quay/CREDENTIALS_UNCHECKABLE", "credentials cannot be checked; retry")
	msgForbidden       = newMessage("quay/FORBIDDEN", "forbidden")
	msgMissingScope    = newMessage("quay/MISSING_SCOPE", "missing scope")
	msgMissingRole     = newMessage("quay/MISSING_ROLE", "missing role")
	msgMissingOrgRole  = newMessage("quay/MISSING_ORG_ROLE", "missing organization role")
	msgUnauthenticated = newMessage("quay/UNAUTHENTICATED", "authentication required")

	msgClientOutdated    = newMessage("quay/CLIENT_OUTDATED", "this version is no longer supported; update to continue")
	msgClientUnversioned = newMessage("quay/CLIENT_VERSION_REQUIRED", "the client must name its platform and version; update to continue")
	msgClientUnsupported = newMessage("quay/CLIENT_PLATFORM_UNSUPPORTED", "this platform is not supported")
)

// messages lists every message, for the test of their translations.
var messages []message

func newMessage(key, text string) message {
	messages = append(messages, message{key, text})
	return message{key, text}
}

// loadMessages builds the bundle of a configuration: glot's built-ins, quay's
// messages, then the files of the directory, which override both.
func (g *Gateway) loadMessages(cfg config.I18n) (*glot.Bundle, error) {
	own, err := fs.Sub(locales, "locales")
	if err != nil {
		return nil, err
	}
	sources := []fs.FS{own}
	if cfg.Directory != "" {
		if _, err := os.ReadDir(cfg.Directory); err != nil {
			return nil, err
		}
		sources = append(sources, os.DirFS(cfg.Directory))
	}
	bundle, err := glot.Load(glot.Options{
		Default: cfg.DefaultLanguage,
		Decode:  yaml.Unmarshal,
		OnMissing: func(m glot.Missing) {
			// Transcoded errors name reasons of the backends, which need
			// no translation here.
			level := slog.LevelDebug
			for _, prefix := range []string{"quay/", "lane/", "trans/", "veto/"} {
				if strings.HasPrefix(m.Key, prefix) {
					level = slog.LevelWarn
				}
			}
			g.logger.Log(context.Background(), level, "quay: missing translation", slog.String("missing", m.String()))
		},
	}, sources...)
	if err != nil {
		return nil, err
	}
	if err := bundle.Check(); err != nil {
		// Such as a locale that lacks some keys, which fall back to the
		// default language.
		g.logger.Debug("quay: message files are incomplete", slog.Any("error", err))
	}
	return bundle, nil
}

// Translate implements [trans.Translator] with the messages of the current
// configuration.
func (g *Gateway) Translate(acceptLanguage, key string, params map[string]any) (string, bool) {
	s := g.current.Load()
	if s == nil {
		return "", false
	}
	return s.messages.Translate(acceptLanguage, key, params)
}

// Context returns ctx with what translates quay's error responses. Use it as
// the base context of the servers, so that requests need no context of their
// own for it.
func (g *Gateway) Context(ctx context.Context) context.Context {
	return trans.WithTranslator(ctx, g)
}

// translate returns text, or its translation under key for r.
func translate(r *http.Request, key, text string) string {
	if t := trans.ContextTranslator(r.Context()); t != nil {
		if s, ok := t.Translate(strings.Join(r.Header["Accept-Language"], ","), key, nil); ok {
			return s
		}
	}
	return text
}

// laneMessage is lane's Options.ErrorMessage.
func (g *Gateway) laneMessage(r *http.Request, reason, text string) string {
	// The internal leg of a transcoding call has its own context.
	if s, ok := g.Translate(strings.Join(r.Header["Accept-Language"], ","), "lane/"+reason, nil); ok {
		text = s
	}
	if w, ok := r.Context().Value(grpcKey{}).(*grpcWriter); ok {
		w.message = text // a gRPC-Web call, whose status quay writes
	}
	return text
}

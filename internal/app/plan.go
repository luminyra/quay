package app

import (
	"net/http"
	"reflect"
	"slices"
	"sync/atomic"

	"github.com/luminyra/quay/internal/config"
)

type changes struct {
	Changed []string `json:"changed,omitempty"`
	Restart []string `json:"restart_required,omitempty"`
}

// plan never mutates the source snapshot. Validate the resulting combination
// before publication, as retained fields may constrain the new ones.
func plan(old, requested *config.Config) (*config.Config, changes) {
	var d changes
	if old == nil {
		return requested, d
	}
	next := *requested
	next.Listeners = slices.Clone(requested.Listeners)
	d.fields("", old, &next, "listeners", "limits", "log")
	if old.Log.Level != next.Log.Level {
		d.Changed = append(d.Changed, "log.level")
	}
	if old.Log.Format != next.Log.Format {
		d.Restart = append(d.Restart, "log.format")
		next.Log.Format = old.Log.Format
	}
	d.fields("limits.", &old.Limits, &next.Limits)
	previous := map[string]config.Listener{}
	for _, l := range old.Listeners {
		previous[l.Name] = l
	}
	if old.Upgrade.Enabled || old.Registration.Enabled {
		// Inherited descriptors and advertised addresses belong to the process.
		requestedByName := map[string]config.Listener{}
		for _, l := range next.Listeners {
			requestedByName[l.Name] = l
			if _, ok := previous[l.Name]; !ok {
				d.Restart = append(d.Restart, "listeners["+l.Name+"]")
			}
		}
		next.Listeners = slices.Clone(old.Listeners)
		for i, l := range next.Listeners {
			if v, ok := requestedByName[l.Name]; ok {
				next.Listeners[i] = v
			} else {
				d.Restart = append(d.Restart, "listeners["+l.Name+"]")
			}
		}
	}
	for i, l := range next.Listeners {
		was, ok := previous[l.Name]
		if !ok {
			d.Changed = append(d.Changed, "listeners["+l.Name+"]")
			continue
		}
		delete(previous, l.Name)
		prefix := "listeners[" + l.Name + "]."
		if was.SiteSet != l.SiteSet {
			d.Changed = append(d.Changed, prefix+"site_set")
			was.SiteSet = l.SiteSet
		}
		if was.TLS != nil && l.TLS != nil && was.TLS.ACME == nil && l.TLS.ACME == nil && !reflect.DeepEqual(was.TLS.Config, l.TLS.Config) {
			t := *was.TLS
			t.Config = l.TLS.Config
			was.TLS = &t
			d.Changed = append(d.Changed, prefix+"tls.certificates")
		}
		if !reflect.DeepEqual(was.Sites, l.Sites) {
			d.Changed = append(d.Changed, prefix+"sites")
		}
		if was.MaxBodyBytes != l.MaxBodyBytes {
			d.Changed = append(d.Changed, prefix+"max_body_bytes")
		}
		was.Sites, was.MaxBodyBytes = l.Sites, l.MaxBodyBytes
		d.retain(prefix, was, l)
		next.Listeners[i] = was
	}
	for _, l := range old.Listeners {
		if _, ok := previous[l.Name]; ok {
			d.Changed = append(d.Changed, "listeners["+l.Name+"]")
		}
	}
	return &next, d
}

func (d *changes) fields(prefix string, old, next any, skip ...string) {
	a, b := reflect.ValueOf(old).Elem(), reflect.ValueOf(next).Elem()
	for i := 0; i < a.NumField(); i++ {
		field := a.Type().Field(i)
		name := field.Tag.Get("toml")
		if name == "-" || slices.Contains(skip, name) || reflect.DeepEqual(a.Field(i).Interface(), b.Field(i).Interface()) {
			continue
		}
		if field.Tag.Get("quay") == "restart" {
			d.Restart = append(d.Restart, prefix+name)
			b.Field(i).Set(a.Field(i))
		} else {
			d.Changed = append(d.Changed, prefix+name)
		}
	}
}

func (d *changes) retain(prefix string, old, next config.Listener) {
	a, b := reflect.ValueOf(old), reflect.ValueOf(next)
	for i := 0; i < a.NumField(); i++ {
		if !reflect.DeepEqual(a.Field(i).Interface(), b.Field(i).Interface()) {
			d.Restart = append(d.Restart, prefix+a.Type().Field(i).Tag.Get("toml"))
		}
	}
}

type liveSite struct {
	next    http.Handler
	current atomic.Pointer[http.Handler]
	last    config.Listener
}

func (s *liveSite) update(l config.Listener) {
	if s.current.Load() != nil && s.last.MaxBodyBytes == l.MaxBodyBytes && reflect.DeepEqual(s.last.Sites, l.Sites) {
		return
	}
	h := siteHandler(l, s.next)
	s.last = l
	s.current.Store(&h)
}
func (s *liveSite) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	(*s.current.Load()).ServeHTTP(w, r)
}

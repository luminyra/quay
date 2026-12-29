package app

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/luminyra/quay/internal/gateway"
)

const maxConfigBytes = 1 << 20

// configPath returns the file that -config or QUAY_CONFIG names, or "".
func configPath(args []string, lookup func(string) (string, bool)) string {
	if lookup == nil {
		lookup = os.LookupEnv
	}
	path, _ := lookup("QUAY_CONFIG")
	for i, a := range args {
		name, ok := strings.CutPrefix(a, "-")
		if !ok {
			continue
		}
		name = strings.TrimPrefix(name, "-")
		switch value, found := strings.CutPrefix(name, "config="); {
		case found:
			path = value
		case name == "config" && i+1 < len(args):
			path = args[i+1]
		}
	}
	return path
}

// replaceConfig writes the request body over the configuration file and
// applies it. A configuration that is rejected leaves the file as it was.
func (a *app) replaceConfig(w http.ResponseWriter, r *http.Request) {
	token, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	// Compared as digests, so that the time taken says nothing of the length.
	got, want := sha256.Sum256([]byte(token)), sha256.Sum256([]byte(a.writeToken))
	if subtle.ConstantTimeCompare(got[:], want[:]) != 1 {
		w.Header().Set("WWW-Authenticate", "Bearer")
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	if a.path == "" {
		http.Error(w, "quay runs without a configuration file; change the source it reads", http.StatusConflict)
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxConfigBytes))
	if err != nil {
		http.Error(w, "the configuration cannot be read: "+err.Error(), http.StatusBadRequest)
		return
	}

	a.writing.Lock()
	defer a.writing.Unlock()
	if r.Method == http.MethodPost {
		candidate, err := a.preview(body)
		if err != nil {
			http.Error(w, "invalid configuration", http.StatusUnprocessableEntity)
			return
		}
		a.mu.Lock()
		cfg, diff := plan(a.applied, &candidate)
		a.mu.Unlock()
		if err := gateway.Check(cfg); err != nil {
			http.Error(w, "invalid effective configuration", http.StatusUnprocessableEntity)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(diff)
		return
	}
	previous, mode, err := readFile(a.path)
	if err == nil {
		err = writeFile(a.path, body, mode)
	}
	if err != nil {
		a.logger.Error("configuration file not written", slog.Any("error", err))
		http.Error(w, "the configuration file cannot be written: "+err.Error(), http.StatusInternalServerError)
		return
	}
	if err := a.reload(); err != nil {
		if restore := writeFile(a.path, previous, mode); restore != nil {
			a.logger.Error("previous configuration file not restored", slog.Any("error", restore))
		} else {
			_ = a.reload()
		}
		http.Error(w, err.Error(), http.StatusUnprocessableEntity)
		return
	}
	a.logger.Info("configuration file replaced", slog.String("peer", r.RemoteAddr))
	_, _ = io.WriteString(w, "applied\n")
}

func readFile(path string) ([]byte, fs.FileMode, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, 0, err
	}
	data, err := os.ReadFile(path)
	return data, info.Mode().Perm(), err
}

// writeFile replaces path, or the file it links to, in one step.
func writeFile(path string, data []byte, mode fs.FileMode) error {
	if target, err := filepath.EvalSymlinks(path); err == nil {
		path = target
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".quay-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name()) // fails once renamed
	if _, err = f.Write(data); err == nil {
		err = f.Chmod(mode)
	}
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

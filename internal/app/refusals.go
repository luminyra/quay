package app

import (
	"context"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/luminyra/sl"
)

// refusals keeps the request log from growing as fast as somebody outside
// asks for what quay refuses. It lets rate lines a second through for such
// requests, after a burst of ten times as many, and once a minute says how
// many it left out.
type refusals struct {
	rate   int
	logger *slog.Logger
	now    func() time.Time

	mu     sync.Mutex
	tokens float64
	last   time.Time
	left   int
	told   time.Time
}

// unlogged is below every level that a logger may have on.
const unlogged = slog.Level(-1 << 10)

func newRefusals(rate int, logger *slog.Logger) *refusals {
	return &refusals{rate: rate, logger: logger, now: time.Now, tokens: float64(10 * rate)}
}

// level is an sl.HTTPConfig.Level: sl.StatusLevel, or unlogged for a refusal
// beyond the rate. A refusal is a 4xx, and the 503 of a route that is full.
func (l *refusals) level(status int) slog.Level {
	if l.rate <= 0 || status != http.StatusServiceUnavailable && (status < 400 || status >= 500) {
		return sl.StatusLevel(status)
	}
	l.mu.Lock()
	now := l.now()
	if !l.last.IsZero() {
		l.tokens = min(float64(10*l.rate), l.tokens+now.Sub(l.last).Seconds()*float64(l.rate))
	}
	l.last = now
	level := sl.StatusLevel(status)
	if l.tokens >= 1 {
		l.tokens--
	} else {
		l.left++
		level = unlogged
	}
	left := 0
	if l.left > 0 && now.Sub(l.told) >= time.Minute {
		left, l.left, l.told = l.left, 0, now
	}
	l.mu.Unlock()
	if left > 0 {
		l.logger.LogAttrs(context.Background(), slog.LevelWarn, "refused requests left out of the log, by access_log.refused_per_second; told once a minute", slog.Int("count", left))
	}
	return level
}

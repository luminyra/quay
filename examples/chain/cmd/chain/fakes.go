package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

// vendor is a fake model vendor with OpenAI's Chat Completions API. A
// message asks for its token counts, "in=1200 out=300" and, of those in,
// "cached=100", or gets the defaults, so that what a call must cost is known
// beforehand.
type vendor struct {
	name string
	mu   sync.Mutex
	mode string // "", "500", "429", "400", "cut" (break a stream), "slow", "pause" (in a stream)
	hits int
}

func (v *vendor) set(mode string) { v.mu.Lock(); v.mode = mode; v.mu.Unlock() }

func (v *vendor) count() int { v.mu.Lock(); defer v.mu.Unlock(); return v.hits }

const (
	defaultInput  = 1000
	defaultOutput = 200
)

func (v *vendor) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/v1/chat/completions" {
		http.NotFound(w, r)
		return
	}
	var in struct {
		Model    string `json:"model"`
		Stream   bool   `json:"stream"`
		Messages []struct {
			Content any `json:"content"`
		} `json:"messages"`
	}
	body, _ := io.ReadAll(r.Body)
	json.Unmarshal(body, &in)
	v.mu.Lock()
	v.hits++
	mode := v.mode
	v.mu.Unlock()
	refuse := func(status int, kind, message string) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"message": message, "type": kind}})
	}
	if r.Header.Get("Authorization") != "Bearer sk-vendor-"+v.name {
		refuse(401, "invalid_request_error", "bad key")
		return
	}
	switch mode {
	case "500":
		refuse(500, "server_error", "the vendor is broken")
		return
	case "429":
		refuse(429, "rate_limit_error", "slow down")
		return
	case "400":
		refuse(400, "invalid_request_error", "no such parameter")
		return
	case "slow":
		time.Sleep(3 * time.Second)
	}
	input, output, cached := int64(defaultInput), int64(defaultOutput), int64(0)
	if n := len(in.Messages); n > 0 {
		for f := range strings.FieldsSeq(fmt.Sprint(in.Messages[n-1].Content)) {
			if s, ok := strings.CutPrefix(f, "in="); ok {
				input, _ = strconv.ParseInt(s, 10, 64)
			}
			if s, ok := strings.CutPrefix(f, "out="); ok {
				output, _ = strconv.ParseInt(s, 10, 64)
			}
			if s, ok := strings.CutPrefix(f, "cached="); ok {
				cached, _ = strconv.ParseInt(s, 10, 64)
			}
		}
	}
	usage := map[string]any{"prompt_tokens": input, "completion_tokens": output, "total_tokens": input + output,
		"prompt_tokens_details": map[string]any{"cached_tokens": cached}}
	id := "chatcmpl-" + strconv.FormatInt(time.Now().UnixNano(), 36)
	if !in.Stream {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"id": id, "object": "chat.completion", "created": time.Now().Unix(), "model": in.Model,
			"choices": []any{map[string]any{"index": 0, "finish_reason": "stop", "message": map[string]any{"role": "assistant", "content": "Hello from " + v.name}}},
			"usage":   usage})
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	send := func(choices []any, usage any) {
		b, _ := json.Marshal(map[string]any{"id": id, "object": "chat.completion.chunk", "created": time.Now().Unix(), "model": in.Model, "choices": choices, "usage": usage})
		fmt.Fprintf(w, "data: %s\n\n", b)
		w.(http.Flusher).Flush()
		time.Sleep(20 * time.Millisecond)
	}
	for i, part := range []string{"Hello", " from ", v.name, "."} {
		if mode == "cut" && i == 2 {
			panic(http.ErrAbortHandler)
		}
		if mode == "pause" && i == 1 {
			time.Sleep(3 * time.Second)
		}
		send([]any{map[string]any{"index": 0, "delta": map[string]any{"role": "assistant", "content": part}, "finish_reason": nil}}, nil)
	}
	send([]any{map[string]any{"index": 0, "delta": map[string]any{}, "finish_reason": "stop"}}, nil)
	send([]any{}, usage)
	fmt.Fprint(w, "data: [DONE]\n\n")
}

// robot is a fake Feishu group robot, for the channel that quiet hours
// hold back.
type robot struct {
	mu    sync.Mutex
	texts []string
}

func (b *robot) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	b.mu.Lock()
	b.texts = append(b.texts, string(body))
	b.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	io.WriteString(w, `{"code":0,"msg":"success","data":{}}`)
}

func (b *robot) count() int { b.mu.Lock(); defer b.mu.Unlock(); return len(b.texts) }

func serve(port int, h http.Handler) error {
	l, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		return err
	}
	go http.Serve(l, h)
	return nil
}

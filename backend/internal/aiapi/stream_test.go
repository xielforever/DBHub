package aiapi

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestStreamAccumulatesDeltas(t *testing.T) {
	upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)
		for _, part := range []string{`{"summary":"`, `hello`, `"}`, ` {`, `"more":1}`} {
			fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{\"content\":%q}}]}\n\n", part)
			flusher.Flush()
		}
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{}}],\"usage\":{\"prompt_tokens\":11,\"completion_tokens\":7}}\n\n")
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer upstream.Close()

	h := New([]Provider{testProvider(upstream.URL + "/v1")})
	h.client = upstream.Client()
	var got strings.Builder
	out, err := h.Stream(context.Background(), "test", "sys", "user", func(delta string) error {
		got.WriteString(delta)
		return nil
	})
	if err != nil {
		t.Fatalf("stream failed: %v", err)
	}
	if got.String() != out.Content || out.Content != `{"summary":"hello"} {"more":1}` {
		t.Fatalf("delta accumulation mismatch: streamed=%q full=%q", got.String(), out.Content)
	}
	if out.PromptTokens != 11 || out.OutputTokens != 7 {
		t.Fatalf("usage mismatch: %+v", out)
	}
}

func TestStreamFallsBackToWholeJSON(t *testing.T) {
	upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"{\"summary\":\"x\"}"}}],"usage":{"prompt_tokens":3,"completion_tokens":2}}`))
	}))
	defer upstream.Close()
	h := New([]Provider{testProvider(upstream.URL + "/v1")})
	h.client = upstream.Client()
	out, err := h.Stream(context.Background(), "test", "s", "u", nil)
	if err != nil || out.Content != `{"summary":"x"}` || out.PromptTokens != 3 {
		t.Fatalf("fallback failed: %+v %v", out, err)
	}
}

func TestStreamClassifiesFailures(t *testing.T) {
	upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("data: {\"error\":{\"message\":\"bad\"}}\n\n"))
	}))
	defer upstream.Close()
	h := New([]Provider{testProvider(upstream.URL + "/v1")})
	h.client = upstream.Client()
	if _, err := h.Stream(context.Background(), "test", "s", "u", nil); !errors.Is(err, ErrUpstream) {
		t.Fatalf("upstream error not classified: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := h.Stream(ctx, "test", "s", "u", nil); !errors.Is(err, ErrUpstream) {
		t.Fatalf("cancel not classified: %v", err)
	}
}

func TestStreamAbortsWhenHandlerFails(t *testing.T) {
	upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"a\"}}]}\n\n"))
		w.(http.Flusher).Flush()
		_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"b\"}}]}\n\n"))
	}))
	defer upstream.Close()
	h := New([]Provider{testProvider(upstream.URL + "/v1")})
	h.client = upstream.Client()
	sentinel := errors.New("client closed")
	_, err := h.Stream(context.Background(), "test", "s", "u", func(string) error { return sentinel })
	if !errors.Is(err, sentinel) {
		t.Fatalf("handler error not propagated: %v", err)
	}
}

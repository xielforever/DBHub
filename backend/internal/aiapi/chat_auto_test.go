package aiapi

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// fakeSearcher 返回固定表清单，用于自动补表测试。
type fakeSearcher struct {
	refs []ObjectRef
	err  error
}

func (f fakeSearcher) SearchTables(_ *http.Request, _ int64, _ string, _ string, _ int) ([]ObjectRef, error) {
	return f.refs, f.err
}

// repairValidator 首次失败、第二次通过，用于验证 AST 有界自修复。
type repairValidator struct {
	mu    sync.Mutex
	calls int
}

func (v *repairValidator) Validate(_ string, _ string, _ string, _ []ObjectSchema) []SQLCheck {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.calls++
	if v.calls == 1 {
		return []SQLCheck{{Code: "objects_and_columns", Status: CheckFailed, Detail: "字段不存在"}}
	}
	return []SQLCheck{{Code: "objects_and_columns", Status: CheckPassed}}
}

func TestChatStreamAutoRoutesExplain(t *testing.T) {
	content := `{"summary":"这是一条只读查询","sql":"","assumptions":[],"uncertainties":[],"references":[],"warnings":[]}`
	upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		flusher := w.(http.Flusher)
		chunk, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"delta": map[string]string{"content": content}}}})
		fmt.Fprintf(w, "data: %s\n\ndata: [DONE]\n\n", chunk)
		flusher.Flush()
	}))
	defer upstream.Close()

	repo := newFakeConversations()
	h := New([]Provider{testProvider(upstream.URL + "/v1")},
		WithMetadata(&fakeMetadata{schema: defaultSchema()}), WithValidator(&fakeValidator{}),
		WithTableSearcher(fakeSearcher{}))
	h.client = upstream.Client()
	h.SetConversations(repo)

	body := `{"request_id":"a993f1c5-90a2-4e0f-b916-5c19e731ea88","connection_id":1,"database":"orders","sql":"SELECT id FROM public.orders"}`
	r := httptest.NewRequest(http.MethodPost, "/api/v1/ai/chat/stream", strings.NewReader(body))
	r = r.WithContext(ctxWithClaims(claimsWithAction(ActionUse)))
	w := httptest.NewRecorder()
	h.ChatStream(w, r)

	if w.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
	raw := w.Body.String()
	for _, want := range []string{"event: step", "event: result", `"resolved_intent":"explain_sql"`, `"context_sources":["editor.full"]`} {
		if !strings.Contains(raw, want) {
			t.Fatalf("missing %s in SSE: %s", want, raw)
		}
	}
	repo.mu.Lock()
	defer repo.mu.Unlock()
	var userContent struct {
		Mode string `json:"mode"`
	}
	if err := json.Unmarshal(repo.messages[0].Content, &userContent); err != nil || userContent.Mode != ModeExplain {
		t.Fatalf("auto route should persist explain mode: %+v %v", userContent, err)
	}
}

func TestChatStreamRepairsRejectedOnce(t *testing.T) {
	content := `{"summary":"查询订单","sql":"SELECT public.orders.id FROM public.orders","assumptions":[],"uncertainties":[],"references":[{"database":"orders","schema":"public","table":"orders"}],"warnings":[]}`
	var mu sync.Mutex
	calls := 0
	upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		calls++
		mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		chunk, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"delta": map[string]string{"content": content}}}})
		fmt.Fprintf(w, "data: %s\n\ndata: [DONE]\n\n", chunk)
		w.(http.Flusher).Flush()
	}))
	defer upstream.Close()

	repo := newFakeConversations()
	h := New([]Provider{testProvider(upstream.URL + "/v1")},
		WithMetadata(&fakeMetadata{schema: defaultSchema()}), WithValidator(&repairValidator{}))
	h.client = upstream.Client()
	h.SetConversations(repo)

	body := `{"request_id":"a993f1c5-90a2-4e0f-b916-5c19e731ea88","connection_id":1,"database":"orders","mode":"generate","prompt":"查询订单","objects":[{"database":"orders","schema":"public","table":"orders"}]}`
	r := httptest.NewRequest(http.MethodPost, "/api/v1/ai/chat/stream", strings.NewReader(body))
	r = r.WithContext(ctxWithClaims(claimsWithAction(ActionUse)))
	w := httptest.NewRecorder()
	h.ChatStream(w, r)

	raw := w.Body.String()
	if !strings.Contains(raw, `"stage":"repairing"`) {
		t.Fatalf("missing repairing step: %s", raw)
	}
	if !strings.Contains(raw, `"status":"ready"`) {
		t.Fatalf("repair should end ready: %s", raw)
	}
	mu.Lock()
	defer mu.Unlock()
	if calls != 2 {
		t.Fatalf("expected two model calls, got %d", calls)
	}
}

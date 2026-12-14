package aiapi

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type fakeIndexValidator struct {
	fakeValidator
	indexFail string
}

func (f *fakeIndexValidator) ValidateIndexes(_ string, _ string, _ []IndexSuggestion, _ []ObjectSchema) SQLCheck {
	if f.indexFail != "" {
		return SQLCheck{Code: "index_ddl", Status: CheckFailed, Detail: f.indexFail}
	}
	return SQLCheck{Code: "index_ddl", Status: CheckPassed}
}

func TestOptimizeBuildResultDeliversFindingsAndIndexSuggestions(t *testing.T) {
	content := `{
		"summary":"orders 表缺少按 amount 过滤的索引，导致全表扫描。",
		"sql":"",
		"assumptions":["基于当前执行计划文本分析"],
		"uncertainties":[],
		"references":[{"database":"orders","schema":"public","table":"orders"}],
		"warnings":[],
		"findings":[{"severity":"high","title":"全表扫描","detail":"Seq Scan on public.orders","location":"Seq Scan"}],
		"index_suggestions":[{"table":"public.orders","columns":["amount"],"ddl":"CREATE INDEX idx_orders_amount ON public.orders (amount)","reason":"加速 amount 范围过滤","impact":"减少扫描行数"}]
	}`
	h := New([]Provider{testProvider("https://example.com/v1")}, WithValidator(&fakeIndexValidator{}))
	raw, hash, err := canonical(ModelInput{
		Mode: ModeOptimize, Dialect: "postgres", Database: "orders",
		SQL: "SELECT id FROM public.orders WHERE amount > 100", ExplainPlan: "Seq Scan on orders",
		Objects: defaultSchema().Objects,
	})
	if err != nil {
		t.Fatalf("canonical failed: %v", err)
	}
	stored := storedContext{
		Mode: ModeOptimize, Dialect: "postgres", Database: "orders",
		Provider: "test", ModelInput: raw, ContextHash: hash,
	}
	result, err := h.buildResult(stored, Completion{Content: content})
	if err != nil {
		t.Fatalf("buildResult failed: %v", err)
	}
	if result.Status != "ready" {
		t.Fatalf("expected ready, got %+v", result)
	}
	if len(result.Findings) != 1 || result.Findings[0].Severity != "high" {
		t.Fatalf("findings mismatch: %+v", result.Findings)
	}
	if len(result.IndexSuggestions) != 1 || !strings.Contains(result.IndexSuggestions[0].DDL, "CREATE INDEX") {
		t.Fatalf("index suggestions mismatch: %+v", result.IndexSuggestions)
	}
}

func TestOptimizeRejectsUnsafeIndexSuggestion(t *testing.T) {
	content := `{
		"summary":"建议调整索引",
		"sql":"",
		"assumptions":[],
		"uncertainties":[],
		"references":[],
		"warnings":[],
		"findings":[{"severity":"medium","title":"索引缺失","detail":"需要补充索引"}],
		"index_suggestions":[{"table":"public.orders","columns":["amount"],"ddl":"DROP TABLE public.orders","reason":"非法测试"}]
	}`
	h := New([]Provider{testProvider("https://example.com/v1")}, WithValidator(&fakeIndexValidator{indexFail: "索引建议包含禁止的 DDL/DML 关键字"}))
	raw, hash, _ := canonical(ModelInput{
		Mode: ModeOptimize, Dialect: "postgres", Database: "orders",
		SQL: "SELECT id FROM public.orders", Objects: defaultSchema().Objects,
	})
	stored := storedContext{
		Mode: ModeOptimize, Dialect: "postgres", Database: "orders",
		Provider: "test", ModelInput: raw, ContextHash: hash,
	}
	result, err := h.buildResult(stored, Completion{Content: content})
	if err != nil {
		t.Fatalf("buildResult failed: %v", err)
	}
	if result.Status != "rejected" {
		t.Fatalf("unsafe index DDL must be rejected: %+v", result)
	}
	if len(result.IndexSuggestions) != 0 {
		t.Fatalf("rejected result must not deliver index suggestions: %+v", result.IndexSuggestions)
	}
}

func TestChatStreamAutoRoutesOptimizeToOptimizeMode(t *testing.T) {
	content := `{"summary":"发现全表扫描","sql":"","assumptions":[],"uncertainties":[],"references":[{"database":"orders","schema":"public","table":"orders"}],"warnings":[],"findings":[{"severity":"high","title":"Seq Scan","detail":"全表扫描 orders"}],"index_suggestions":[{"table":"public.orders","columns":["amount"],"ddl":"CREATE INDEX idx_orders_amount ON public.orders (amount)","reason":"避免全表扫描"}]}`
	upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		chunk, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"delta": map[string]string{"content": content}}}})
		fmt.Fprintf(w, "data: %s\n\ndata: [DONE]\n\n", chunk)
		w.(http.Flusher).Flush()
	}))
	defer upstream.Close()

	repo := newFakeConversations()
	h := New([]Provider{testProvider(upstream.URL + "/v1")},
		WithMetadata(&fakeMetadata{schema: defaultSchema()}),
		WithValidator(&fakeIndexValidator{}),
		WithTableSearcher(fakeSearcher{refs: []ObjectRef{{Database: "orders", Schema: "public", Table: "orders"}}}))
	h.client = upstream.Client()
	h.SetConversations(repo)

	body := `{"request_id":"a993f1c5-90a2-4e0f-b916-5c19e731ea88","connection_id":1,"database":"orders","prompt":"帮我优化这条慢查询","sql":"SELECT id FROM public.orders WHERE amount > 100","explain_plan":"Seq Scan on public.orders"}`
	r := httptest.NewRequest(http.MethodPost, "/api/v1/ai/chat/stream", strings.NewReader(body))
	r = r.WithContext(ctxWithClaims(claimsWithAction(ActionUse)))
	w := httptest.NewRecorder()
	h.ChatStream(w, r)

	if w.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
	raw := w.Body.String()
	for _, want := range []string{`"mode":"optimize"`, `"status":"ready"`, `"index_suggestions"`, `"findings"`} {
		if !strings.Contains(raw, want) {
			t.Fatalf("missing %s in optimize SSE output: %s", want, raw)
		}
	}
}

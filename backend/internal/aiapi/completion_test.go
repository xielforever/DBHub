package aiapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/user/dbhub/internal/auth"
)

type fakeValidator struct {
	failCode string
	calls    int
}

func (f *fakeValidator) Validate(_ string, _ string, sql string, objects []ObjectSchema) []SQLCheck {
	f.calls++
	if f.failCode == "" {
		return []SQLCheck{
			{Code: "single_read_only_statement", Status: CheckPassed},
			{Code: "objects_and_columns", Status: CheckPassed},
			{Code: "functions", Status: CheckPassed},
		}
	}
	return []SQLCheck{{Code: f.failCode, Status: CheckFailed, Detail: "校验未通过"}}
}

type completionFixture struct {
	handler  *Handler
	contexts ContextStore
	requests RequestStore
	upstream *httptest.Server
	calls    *int32
	context  CompletionInput
}

func newCompletionFixture(t *testing.T, modelContent string, validator SQLValidator) *completionFixture {
	t.Helper()
	var calls int32
	upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&calls, 1)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{{"message": map[string]string{"content": modelContent}}},
			"usage":   map[string]int{"prompt_tokens": 42, "completion_tokens": 7},
		})
	}))
	t.Cleanup(upstream.Close)

	contexts := NewMemoryContextStore()
	requests := NewMemoryRequestStore()
	h := New([]Provider{testProvider(upstream.URL + "/v1")},
		WithContextStore(contexts), WithRequestStore(requests), WithValidator(validator),
		WithMetadata(&fakeMetadata{schema: defaultSchema()}))
	h.client = upstream.Client()

	// 直接写入一份预览上下文，避免测试依赖预览接口内部细节。
	input := ModelInput{
		Mode: ModeGenerate, Dialect: "postgres", Database: "orders",
		Prompt: "查金额", Objects: defaultSchema().Objects,
	}
	raw, hash, err := canonical(input)
	if err != nil {
		t.Fatalf("canonical failed: %v", err)
	}
	id := "0123456789abcdef0123456789abcdef"
	rec := storedContext{
		SubjectID: 7, WorkspaceID: 3, ConnectionID: 1, Database: "orders",
		Mode: ModeGenerate, Provider: "test", Dialect: "postgres",
		PromptVer: promptVersion, ContextHash: hash, ModelInput: raw,
		ExpiresAt: time.Now().Add(PreviewTTL),
	}
	payload, _ := json.Marshal(rec)
	if err := contexts.Save(t.Context(), id, payload, PreviewTTL); err != nil {
		t.Fatalf("seed context failed: %v", err)
	}
	return &completionFixture{
		handler: h, contexts: contexts, requests: requests, upstream: upstream, calls: &calls,
		context: CompletionInput{
			RequestID: "a993f1c5-90a2-4e0f-b916-5c19e731ea88",
			ContextID: id, ContextHash: hash,
		},
	}
}

func postCompletion(t *testing.T, h *Handler, in CompletionInput, claims *auth.Claims) *httptest.ResponseRecorder {
	t.Helper()
	body, _ := json.Marshal(in)
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, "/api/v1/ai/sql/completions", strings.NewReader(string(body)))
	r = r.WithContext(ctxWithClaims(claims))
	h.Completion(w, r)
	return w
}

func TestCompletionRequiresActionAndDependencies(t *testing.T) {
	f := newCompletionFixture(t, `{}`, &fakeValidator{})
	if w := postCompletion(t, f.handler, f.context, &auth.Claims{Subject: 3, Role: "developer"}); w.Code != http.StatusForbidden {
		t.Fatalf("legacy session reached completion: %d", w.Code)
	}

	h := New([]Provider{testProvider(f.upstream.URL + "/v1")}, WithContextStore(NewMemoryContextStore()))
	if w := postCompletion(t, h, f.context, claimsWithAction(ActionUse)); w.Code != http.StatusServiceUnavailable {
		t.Fatalf("missing dependencies did not fail closed: %d", w.Code)
	}
}

func TestCompletionRejectsInvalidRequestID(t *testing.T) {
	f := newCompletionFixture(t, `{}`, &fakeValidator{})
	bad := f.context
	bad.RequestID = "not-a-uuid"
	if w := postCompletion(t, f.handler, bad, claimsWithAction(ActionUse)); w.Code != http.StatusBadRequest {
		t.Fatalf("invalid uuid accepted: %d", w.Code)
	}
}

func TestCompletionDeliversReadyResultAndReplaysWithoutRecall(t *testing.T) {
	content := `{"summary":"按订单汇总","sql":"SELECT public.orders.id FROM public.orders","assumptions":["按当前日期"],"uncertainties":[],"references":[{"database":"orders","schema":"public","table":"orders"}],"warnings":[]}`
	validator := &fakeValidator{}
	f := newCompletionFixture(t, content, validator)

	w := postCompletion(t, f.handler, f.context, claimsWithAction(ActionUse))
	if w.Code != http.StatusOK {
		t.Fatalf("completion failed: %d %s", w.Code, w.Body.String())
	}
	var payload struct {
		Data CompletionResult `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &payload); err != nil {
		t.Fatalf("response invalid: %v", err)
	}
	result := payload.Data
	if result.Status != "ready" || result.RequestStatus != RequestSucceeded || result.SQL == "" {
		t.Fatalf("unexpected result: %+v", result)
	}
	if result.Model != "test-model" || result.Usage == nil || result.Usage.PromptTokens != 42 {
		t.Fatalf("model or usage projection wrong: %+v", result)
	}
	if validator.calls != 1 {
		t.Fatalf("validator not called once: %d", validator.calls)
	}

	// 相同编号重放必须返回原结果，不再调用模型或校验器。
	w = postCompletion(t, f.handler, f.context, claimsWithAction(ActionUse))
	if w.Code != http.StatusOK {
		t.Fatalf("replay failed: %d", w.Code)
	}
	if atomic.LoadInt32(f.calls) != 1 || validator.calls != 1 {
		t.Fatalf("replay re-invoked model or validator: model=%d validator=%d", atomic.LoadInt32(f.calls), validator.calls)
	}

	// 上下文已消费，换一个编号再提交必须失败而不是重复调用模型。
	other := f.context
	other.RequestID = "bbbbbbbb-1111-2222-3333-444444444444"
	if w := postCompletion(t, f.handler, other, claimsWithAction(ActionUse)); w.Code != http.StatusConflict {
		t.Fatalf("consumed context reused: %d", w.Code)
	}
	if atomic.LoadInt32(f.calls) != 1 {
		t.Fatal("model called for consumed context")
	}
}

func TestCompletionRejectsUnsafeOrInconsistentOutput(t *testing.T) {
	cases := map[string]struct {
		content string
		want    string
	}{
		"validator-failure": {
			content: `{"summary":"x","sql":"DROP TABLE public.orders","assumptions":[],"uncertainties":[],"references":[{"database":"orders","schema":"public","table":"orders"}],"warnings":[]}`,
			want:    "rejected",
		},
		"explain-with-sql": {
			content: `{"summary":"x","sql":"SELECT 1","assumptions":[],"uncertainties":[],"references":[],"warnings":[]}`,
			want:    "rejected",
		},
		"unknown-reference": {
			content: `{"summary":"x","sql":"SELECT 1","assumptions":[],"uncertainties":[],"references":[{"database":"orders","schema":"public","table":"secret"}],"warnings":[]}`,
			want:    "rejected",
		},
		"no-references": {
			content: `{"summary":"x","sql":"SELECT 1","assumptions":[],"uncertainties":[],"references":[],"warnings":[]}`,
			want:    "rejected",
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			v := &fakeValidator{failCode: "single_read_only_statement"}
			if name != "validator-failure" {
				v = &fakeValidator{}
			}
			f := newCompletionFixture(t, tc.content, v)
			if name == "explain-with-sql" {
				// 用解释模式的上下文复现模式不匹配。
				input := ModelInput{Mode: ModeExplain, Dialect: "postgres", Database: "orders", SQL: "SELECT 1", SQLSource: SQLSourceFull}
				raw, hash, _ := canonical(input)
				rec := storedContext{
					SubjectID: 7, WorkspaceID: 3, ConnectionID: 1, Database: "orders",
					Mode: ModeExplain, Provider: "test", Dialect: "postgres",
					PromptVer: promptVersion, ContextHash: hash, ModelInput: raw,
					ExpiresAt: time.Now().Add(PreviewTTL),
				}
				payload, _ := json.Marshal(rec)
				id := "ffffffffffffffffffffffffffffffff"
				if err := f.contexts.Save(t.Context(), id, payload, PreviewTTL); err != nil {
					t.Fatalf("seed explain context: %v", err)
				}
				f.context.ContextID, f.context.ContextHash = id, hash
			}
			w := postCompletion(t, f.handler, f.context, claimsWithAction(ActionUse))
			if w.Code != http.StatusOK {
				t.Fatalf("unexpected http status: %d %s", w.Code, w.Body.String())
			}
			var payload struct {
				Data CompletionResult `json:"data"`
			}
			if err := json.Unmarshal(w.Body.Bytes(), &payload); err != nil {
				t.Fatalf("response invalid: %v", err)
			}
			if payload.Data.Status != tc.want {
				t.Fatalf("expected %s, got %+v", tc.want, payload.Data)
			}
			if payload.Data.SQL != "" {
				t.Fatalf("rejected result carried SQL: %q", payload.Data.SQL)
			}
		})
	}
}

func TestCompletionRejectsMalformedModelJSON(t *testing.T) {
	f := newCompletionFixture(t, "```json\n{\"summary\":\"x\"}\n```", &fakeValidator{})
	w := postCompletion(t, f.handler, f.context, claimsWithAction(ActionUse))
	if w.Code != http.StatusBadGateway {
		t.Fatalf("malformed model output accepted: %d", w.Code)
	}
	if !strings.Contains(w.Body.String(), "50202") {
		t.Fatalf("wrong error code: %s", w.Body.String())
	}
}

func TestCompletionStatusRequiresOwnRequest(t *testing.T) {
	content := `{"summary":"说明","sql":"","assumptions":[],"uncertainties":[],"references":[],"warnings":[]}`
	f := newCompletionFixture(t, content, &fakeValidator{})
	postCompletion(t, f.handler, f.context, claimsWithAction(ActionUse))

	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodGet, "/api/v1/ai/sql/completions/"+f.context.RequestID, nil)
	r.SetPathValue("request_id", f.context.RequestID)
	r = r.WithContext(ctxWithClaims(claimsWithAction(ActionUse)))
	f.handler.CompletionStatus(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("owner cannot read status: %d %s", w.Code, w.Body.String())
	}

	// 另一个主体读取同一编号必须 404，不能跨用户枚举。
	otherW := httptest.NewRecorder()
	otherR := httptest.NewRequest(http.MethodGet, "/api/v1/ai/sql/completions/"+f.context.RequestID, nil)
	otherR.SetPathValue("request_id", f.context.RequestID)
	other := claimsWithAction(ActionUse)
	other.Subject = 99
	other.WorkspaceID = 4
	otherR = otherR.WithContext(ctxWithClaims(other))
	f.handler.CompletionStatus(otherW, otherR)
	if otherW.Code != http.StatusNotFound {
		t.Fatalf("cross-user status leaked: %d", otherW.Code)
	}
}

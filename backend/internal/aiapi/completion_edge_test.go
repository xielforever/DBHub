package aiapi

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/user/dbhub/internal/auth"
)

// 模型返回的可执行 SQL 未通过只读校验时必须 rejected，且不得回传 sql。
func TestCompletionRejectsUnsafeModelSQL(t *testing.T) {
	content := `{"summary":"删除订单","sql":"DELETE FROM public.orders","assumptions":[],"uncertainties":[],"references":[{"database":"orders","schema":"public","table":"orders"}],"warnings":[]}`
	f := newCompletionFixture(t, content, CopilotValidatorStub{failCode: "single_read_only_statement"})
	w := postCompletion(t, f.handler, f.context, claimsWithAction(ActionUse))
	if w.Code != http.StatusOK {
		t.Fatalf("unsafe model SQL should be a business rejection, got %d", w.Code)
	}
	var payload struct {
		Data CompletionResult `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &payload); err != nil {
		t.Fatalf("response invalid: %v", err)
	}
	if payload.Data.Status != "rejected" {
		t.Fatalf("status = %q, want rejected", payload.Data.Status)
	}
	if payload.Data.SQL != "" {
		t.Fatalf("rejected result leaked SQL: %q", payload.Data.SQL)
	}
	// 原文仍以编码形式落在 raw body 中也不允许出现可复制字段。
	if len(payload.Data.Validation.Checks) == 0 {
		t.Fatal("rejected result missing validation checks")
	}
}

// 同一用户已有在途请求时必须返回 429 且不写入成功结果。
func TestCompletionRejectsConcurrentUserRequest(t *testing.T) {
	content := `{"summary":"ok","sql":"SELECT public.orders.id FROM public.orders","assumptions":[],"uncertainties":[],"references":[{"database":"orders","schema":"public","table":"orders"}],"warnings":[]}`
	f := newCompletionFixture(t, content, &fakeValidator{})
	if !f.handler.claimUser(7) {
		t.Fatal("failed to hold user slot")
	}
	defer f.handler.releaseUser(7)
	w := postCompletion(t, f.handler, f.context, claimsWithAction(ActionUse))
	if w.Code != http.StatusTooManyRequests {
		t.Fatalf("concurrent request not throttled: %d", w.Code)
	}
}

// 预览上下文过期后必须拒绝，不得继续调用模型。
func TestCompletionRejectsExpiredContext(t *testing.T) {
	content := `{"summary":"ok","sql":"SELECT public.orders.id FROM public.orders","assumptions":[],"uncertainties":[],"references":[{"database":"orders","schema":"public","table":"orders"}],"warnings":[]}`
	f := newCompletionFixture(t, content, &fakeValidator{})
	// 覆盖为已过期的上下文。
	rec := storedContext{
		SubjectID: 7, WorkspaceID: 3, ConnectionID: 1, Database: "orders",
		Mode: ModeGenerate, Provider: "test", Dialect: "postgres",
		PromptVer: promptVersion, ContextHash: f.context.ContextHash,
		ModelInput: []byte(`{"mode":"generate","dialect":"postgres","database":"orders","prompt":"x","objects":[]}`),
		ExpiresAt:  time.Now().Add(-time.Minute),
	}
	payload, _ := json.Marshal(rec)
	// 先消费掉夹具里的有效上下文，再放入已过期的同名记录（存储不允许覆盖）。
	if _, err := f.contexts.Take(t.Context(), f.context.ContextID); err != nil {
		t.Fatalf("clear seeded context: %v", err)
	}
	if err := f.contexts.Save(t.Context(), f.context.ContextID, payload, PreviewTTL); err != nil {
		t.Fatalf("seed expired context: %v", err)
	}
	w := postCompletion(t, f.handler, f.context, claimsWithAction(ActionUse))
	if w.Code != http.StatusConflict {
		t.Fatalf("expired context accepted: %d %s", w.Code, w.Body.String())
	}
	if got := f.handler.active[7]; got {
		t.Fatal("user slot leaked after failure")
	}
}

// 上下文属于其他主体时不得复用。
func TestCompletionRejectsForeignContext(t *testing.T) {
	content := `{"summary":"ok","sql":"SELECT public.orders.id FROM public.orders","assumptions":[],"uncertainties":[],"references":[{"database":"orders","schema":"public","table":"orders"}],"warnings":[]}`
	f := newCompletionFixture(t, content, &fakeValidator{})
	other := claimsWithAction(ActionUse)
	other.Subject = 8
	w := postCompletion(t, f.handler, f.context, other)
	if w.Code != http.StatusConflict {
		t.Fatalf("foreign context accepted: %d", w.Code)
	}
}

// 内存上下文存储必须遵守 TTL，过期后不可读取。
func TestMemoryContextStoreExpires(t *testing.T) {
	store := NewMemoryContextStore()
	if err := store.Save(t.Context(), "k", []byte("v"), 10*time.Millisecond); err != nil {
		t.Fatalf("save: %v", err)
	}
	time.Sleep(20 * time.Millisecond)
	raw, err := store.Take(t.Context(), "k")
	if err != nil || raw != nil {
		t.Fatalf("expired context readable: %v %v", raw, err)
	}
}

// CopilotValidatorStub 让测试无需真实 AST 即可指定失败项。
type CopilotValidatorStub struct{ failCode string }

func (s CopilotValidatorStub) Validate(string, string, string, []ObjectSchema) []SQLCheck {
	return []SQLCheck{{Code: s.failCode, Status: CheckFailed, Detail: "校验未通过"}}
}

var _ SQLValidator = CopilotValidatorStub{}
var _ = auth.Claims{}

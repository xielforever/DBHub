package aiapi

import (
	"encoding/json"
	"net/http"
	"testing"
)

// 完成请求的响应必须回填 request_id，否则客户端无法用同一编号核实或重放。
func TestCompletionEchoesRequestID(t *testing.T) {
	content := `{"summary":"说明","sql":"SELECT public.orders.id FROM public.orders","assumptions":[],"uncertainties":[],"references":[{"database":"orders","schema":"public","table":"orders"}],"warnings":[]}`
	f := newCompletionFixture(t, content, &fakeValidator{})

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
	if payload.Data.RequestID != f.context.RequestID {
		t.Fatalf("request_id = %q, want %q", payload.Data.RequestID, f.context.RequestID)
	}
}

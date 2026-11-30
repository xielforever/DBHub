package aiapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/user/dbhub/internal/auth"
	"github.com/user/dbhub/internal/iam"
)

func testProvider(endpoint string) Provider {
	return Provider{ID: "test", Label: "测试模型", BaseURL: endpoint, Model: "test-model", APIKey: "test-key"}
}

// claimsWithAction 构造一个可通过 ai.use 检查的矩阵快照。
// ai.use 依赖 query.read 与 catalog.metadata，而两者又分别依赖各自的 .page
// 动作，因此快照必须包含完整依赖链。
func claimsWithAction(action string) *auth.Claims {
	actions := []string{"query.page", "query.read", "catalog.page", "catalog.metadata", action}
	snapshot := &iam.Snapshot{
		Target: true, Subject: 7, WorkspaceID: 3, MembershipVersion: 1,
		ConfigVersion: 1, AuthorizationEpoch: 1,
		Actions: append([]string{}, actions...),
		Sources: []iam.Source{{ID: "role:test", Actions: append([]string{}, actions...)}},
	}
	return &auth.Claims{Subject: 7, WorkspaceID: 3, IAM: snapshot}
}

func ctxWithClaims(c *auth.Claims) context.Context {
	return context.WithValue(context.Background(), auth.ClaimsContextKey, c)
}

func TestStatusRequiresActionAndHidesSecrets(t *testing.T) {
	upstream := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer upstream.Close()
	h := New([]Provider{testProvider(upstream.URL + "/v1")})

	// 未授予 ai.use 的普通会话必须被拒绝。
	w := httptest.NewRecorder()
	r := httptest.NewRequest("GET", "/api/v1/ai/status", nil)
	r = r.WithContext(ctxWithClaims(&auth.Claims{Subject: 9, Role: "developer"}))
	h.Status(w, r)
	if w.Code != http.StatusForbidden {
		t.Fatalf("legacy session obtained AI status: %d", w.Code)
	}

	// 授予后返回供应方列表，且不含密钥与完整端点。
	w = httptest.NewRecorder()
	r = httptest.NewRequest("GET", "/api/v1/ai/status", nil)
	r = r.WithContext(ctxWithClaims(claimsWithAction(ActionUse)))
	h.Status(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("unexpected status: %d %s", w.Code, w.Body.String())
	}
	body := w.Body.String()
	if strings.Contains(body, "test-key") || strings.Contains(body, upstream.URL) {
		t.Fatal("status leaked provider secret or endpoint")
	}
	var payload struct {
		Data struct {
			Configured bool                `json:"configured"`
			Providers  []map[string]string `json:"providers"`
		} `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &payload); err != nil {
		t.Fatalf("status response invalid: %v", err)
	}
	if !payload.Data.Configured || len(payload.Data.Providers) != 1 || payload.Data.Providers[0]["id"] != "test" || payload.Data.Providers[0]["model"] != "test-model" {
		t.Fatalf("status projection mismatch: %+v", payload.Data)
	}
}

func TestStatusWithoutProvidersIsNotConfigured(t *testing.T) {
	h := New(nil)
	w := httptest.NewRecorder()
	r := httptest.NewRequest("GET", "/api/v1/ai/status", nil)
	r = r.WithContext(ctxWithClaims(claimsWithAction(ActionUse)))
	h.Status(w, r)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"configured":false`) {
		t.Fatalf("empty provider set must report unconfigured: %d %s", w.Code, w.Body.String())
	}
}

func TestInvalidProvidersAreNotUsed(t *testing.T) {
	for name, provider := range map[string]Provider{
		"http":       {ID: "a", BaseURL: "http://api.example.com/v1", Model: "m", APIKey: "k"},
		"no-key":     {ID: "a", BaseURL: "https://api.example.com/v1", Model: "m"},
		"no-model":   {ID: "a", BaseURL: "https://api.example.com/v1", APIKey: "k"},
		"userinfo":   {ID: "a", BaseURL: "https://u:p@api.example.com/v1", Model: "m", APIKey: "k"},
		"query":      {ID: "a", BaseURL: "https://api.example.com/v1?x=1", Model: "m", APIKey: "k"},
		"upper-id":   {ID: "A", BaseURL: "https://api.example.com/v1", Model: "m", APIKey: "k"},
		"empty-host": {ID: "a", BaseURL: "https://", Model: "m", APIKey: "k"},
	} {
		if h := New([]Provider{provider}); h.Configured() {
			t.Fatalf("%s: invalid provider accepted", name)
		}
	}
}

func TestCompleteUsesJsonModeAndBoundsResponse(t *testing.T) {
	var seen map[string]any
	upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" || r.Header.Get("Authorization") != "Bearer test-key" {
			t.Errorf("provider request contract mismatch: %s", r.URL.Path)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if err := json.NewDecoder(r.Body).Decode(&seen); err != nil {
			t.Errorf("request body invalid: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"{\"summary\":\"ok\"}"}}],"usage":{"prompt_tokens":11,"completion_tokens":3}}`))
	}))
	defer upstream.Close()

	h := New([]Provider{testProvider(upstream.URL + "/v1")})
	h.client = upstream.Client()
	out, err := h.Complete(context.Background(), "test", "system", `{"task":"x"}`)
	if err != nil {
		t.Fatalf("complete failed: %v", err)
	}
	if out.Content != `{"summary":"ok"}` || out.PromptTokens != 11 || out.OutputTokens != 3 {
		t.Fatalf("unexpected completion: %+v", out)
	}
	if seen["model"] != "test-model" || seen["stream"] != false {
		t.Fatalf("request shape mismatch: %+v", seen)
	}
	format, _ := seen["response_format"].(map[string]any)
	if format["type"] != "json_object" {
		t.Fatalf("response_format not json_object: %+v", seen["response_format"])
	}
	messages, _ := seen["messages"].([]any)
	if len(messages) != 2 {
		t.Fatalf("message count mismatch: %+v", seen["messages"])
	}
}

func TestCompleteRejectsUntrustedTLSAndLargeBodies(t *testing.T) {
	upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"` + strings.Repeat("a", MaxResponseBytes+16) + `"}}]}`))
	}))
	defer upstream.Close()

	// 默认客户端必须拒绝自签名证书。
	h := New([]Provider{testProvider(upstream.URL + "/v1")})
	if _, err := h.Complete(context.Background(), "test", "s", "u"); !errors.Is(err, ErrUpstream) {
		t.Fatalf("untrusted certificate accepted: %v", err)
	}

	// 受信客户端下，超限响应必须判为无效输出而不是成功。
	h.client = upstream.Client()
	if _, err := h.Complete(context.Background(), "test", "s", "u"); !errors.Is(err, ErrOutput) {
		t.Fatalf("oversized response accepted: %v", err)
	}
}

func TestCompleteClassifiesUpstreamFailures(t *testing.T) {
	upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusPaymentRequired)
		_, _ = w.Write([]byte(`secret-detail`))
	}))
	defer upstream.Close()
	h := New([]Provider{testProvider(upstream.URL + "/v1")})
	h.client = upstream.Client()
	_, err := h.Complete(context.Background(), "test", "s", "u")
	if !errors.Is(err, ErrUpstream) {
		t.Fatalf("upstream failure not classified: %v", err)
	}
	if strings.Contains(err.Error(), "secret-detail") || strings.Contains(err.Error(), upstream.URL) {
		t.Fatalf("error leaked upstream detail: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), time.Nanosecond)
	defer cancel()
	if _, err := h.Complete(ctx, "test", "s", "u"); err == nil {
		t.Fatal("timeout not reported")
	}
}

func TestStatusRequiresCurrentActionDependency(t *testing.T) {
	upstream := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer upstream.Close()
	h := New([]Provider{testProvider(upstream.URL + "/v1")})
	// 只有 ai.use、缺少其依赖的会话不能通过。
	snapshot := &iam.Snapshot{
		Target: true, Subject: 7, WorkspaceID: 3, MembershipVersion: 1,
		ConfigVersion: 1, AuthorizationEpoch: 1,
		Actions: []string{ActionUse},
		Sources: []iam.Source{{ID: "role:partial", Actions: []string{ActionUse}}},
	}
	w := httptest.NewRecorder()
	r := httptest.NewRequest("GET", "/api/v1/ai/status", nil)
	r = r.WithContext(ctxWithClaims(&auth.Claims{Subject: 7, IAM: snapshot}))
	h.Status(w, r)
	if w.Code != http.StatusForbidden {
		t.Fatalf("missing dependency obtained AI access: %d", w.Code)
	}
}

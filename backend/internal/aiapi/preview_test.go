package aiapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/user/dbhub/internal/auth"
)

type fakeMetadata struct {
	schema TargetSchema
	err    error
	refs   []ObjectRef
	calls  int
}

func (f *fakeMetadata) SchemaObjects(_ *http.Request, _ int64, _ string, refs []ObjectRef) (TargetSchema, error) {
	f.calls++
	f.refs = refs
	return f.schema, f.err
}

func previewHandler(t *testing.T, meta MetadataSource, store ContextStore) *Handler {
	t.Helper()
	upstream := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	t.Cleanup(upstream.Close)
	return New([]Provider{testProvider(upstream.URL + "/v1")},
		WithMetadata(meta), WithContextStore(store))
}

func postPreview(t *testing.T, h *Handler, body string, claims *auth.Claims) *httptest.ResponseRecorder {
	t.Helper()
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, "/api/v1/ai/sql/previews", strings.NewReader(body))
	r = r.WithContext(ctxWithClaims(claims))
	h.Preview(w, r)
	return w
}

func defaultSchema() TargetSchema {
	return TargetSchema{Dialect: "postgres", Objects: []ObjectSchema{{
		Database: "orders", Schema: "public", Table: "orders",
		Columns: []Column{
			{Name: "id", Type: "bigint", Nullable: false},
			{Name: "amount", Type: "numeric", Nullable: false},
		},
	}}}
}

func TestPreviewRequiresAction(t *testing.T) {
	h := previewHandler(t, &fakeMetadata{schema: defaultSchema()}, NewMemoryContextStore())
	w := postPreview(t, h, `{"mode":"generate","provider":"test","connection_id":1,"database":"orders","prompt":"x","objects":[{"database":"orders","schema":"public","table":"orders"}]}`,
		&auth.Claims{Subject: 3, Role: "developer"})
	if w.Code != http.StatusForbidden {
		t.Fatalf("legacy session reached preview: %d", w.Code)
	}
}

func TestPreviewRejectsInvalidModeCombinations(t *testing.T) {
	meta := &fakeMetadata{schema: defaultSchema()}
	h := previewHandler(t, meta, NewMemoryContextStore())
	claims := claimsWithAction(ActionUse)
	for name, body := range map[string]string{
		"generate-without-objects": `{"mode":"generate","provider":"test","connection_id":1,"database":"orders","prompt":"x"}`,
		"generate-with-sql":        `{"mode":"generate","provider":"test","connection_id":1,"database":"orders","prompt":"x","sql":"SELECT 1","objects":[{"database":"orders","schema":"public","table":"orders"}]}`,
		"fix-without-error":        `{"mode":"fix","provider":"test","connection_id":1,"database":"orders","sql":"SELECT 1"}`,
		"optimize-without-sql":     `{"mode":"optimize","provider":"test","connection_id":1,"database":"orders","prompt":"x"}`,
		"unknown-mode":             `{"mode":"unknown","provider":"test","connection_id":1,"database":"orders","prompt":"x"}`,
		"bad-sql-source":           `{"mode":"explain","provider":"test","connection_id":1,"database":"orders","sql":"SELECT 1","sql_source":"paragraph"}`,
		"missing-database":         `{"mode":"explain","provider":"test","connection_id":1,"sql":"SELECT 1"}`,
	} {
		if w := postPreview(t, h, body, claims); w.Code != http.StatusBadRequest {
			t.Fatalf("%s: expected 400, got %d %s", name, w.Code, w.Body.String())
		}
	}
	if meta.calls != 0 {
		t.Fatal("invalid request reached metadata reads")
	}
}

func TestPreviewAcceptsQuestionForExplain(t *testing.T) {
	// 解释/纠错模式允许携带用户问题（prompt），用于回答“这段 SQL 有什么问题”。
	meta := &fakeMetadata{schema: defaultSchema()}
	h := previewHandler(t, meta, NewMemoryContextStore())
	body := `{"mode":"explain","provider":"test","connection_id":1,"database":"orders","prompt":"这段查询会不会全表扫描","sql":"SELECT 1"}`
	if w := postPreview(t, h, body, claimsWithAction(ActionUse)); w.Code != http.StatusOK {
		t.Fatalf("explain with question rejected: %d %s", w.Code, w.Body.String())
	}
}

func TestPreviewUsesServerReadStructureAndOneTimeContext(t *testing.T) {
	meta := &fakeMetadata{schema: defaultSchema()}
	store := NewMemoryContextStore()
	h := previewHandler(t, meta, store)

	// 客户端伪造字段：服务端必须以重新读取的结构为准。
	body := `{"mode":"generate","provider":"test","connection_id":1,"database":"orders","prompt":"查金额",
		"objects":[{"database":"orders","schema":"public","table":"orders"}]}`
	w := postPreview(t, h, body, claimsWithAction(ActionUse))
	if w.Code != http.StatusOK {
		t.Fatalf("preview failed: %d %s", w.Code, w.Body.String())
	}
	var payload struct {
		Data PreviewResponse `json:"data"`
	}
	if err := decodeBody(w, &payload); err != nil {
		t.Fatalf("response invalid: %v", err)
	}
	data := payload.Data
	if data.ContextID == "" || len(data.ContextID) != 32 {
		t.Fatalf("context id not 128-bit hex: %q", data.ContextID)
	}
	if len(data.ContextHash) != 64 || data.Dialect != "postgres" || data.Provider != "test" {
		t.Fatalf("unexpected projection: %+v", data)
	}
	if len(data.ModelInput.Objects) != 1 || len(data.ModelInput.Objects[0].Columns) != 2 {
		t.Fatalf("model input not from server structure: %+v", data.ModelInput)
	}
	if len(meta.refs) != 1 || meta.refs[0].Table != "orders" {
		t.Fatalf("metadata adapter not called with client refs: %+v", meta.refs)
	}
	if strings.Contains(w.Body.String(), "test-key") {
		t.Fatal("preview leaked provider secret")
	}

	// 上下文只能被消费一次，且取回的内容与预览一致。
	first, err := store.Take(t.Context(), data.ContextID)
	if err != nil || first == nil {
		t.Fatalf("context not stored: %v", err)
	}
	second, err := store.Take(t.Context(), data.ContextID)
	if err != nil || second != nil {
		t.Fatal("context reusable after consumption")
	}
}

func TestPreviewRejectsUnknownProviderAndPartialObjects(t *testing.T) {
	meta := &fakeMetadata{schema: defaultSchema()}
	h := previewHandler(t, meta, NewMemoryContextStore())
	claims := claimsWithAction(ActionUse)

	w := postPreview(t, h, `{"mode":"generate","provider":"missing","connection_id":1,"database":"orders","prompt":"x","objects":[{"database":"orders","schema":"public","table":"orders"}]}`, claims)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("unknown provider accepted: %d", w.Code)
	}

	// 适配器只返回 1 个对象而请求声明 2 个时必须整体失败，不能交付部分上下文。
	meta.schema = TargetSchema{Dialect: "postgres", Objects: defaultSchema().Objects}
	body := `{"mode":"explain","provider":"test","connection_id":1,"database":"orders","sql":"SELECT 1",
		"objects":[{"database":"orders","schema":"public","table":"orders"},{"database":"orders","schema":"public","table":"items"}]}`
	if w := postPreview(t, h, body, claims); w.Code != http.StatusForbidden {
		t.Fatalf("partial context delivered: %d %s", w.Code, w.Body.String())
	}
}

func TestPreviewExplainsWithoutObjects(t *testing.T) {
	meta := &fakeMetadata{schema: TargetSchema{Dialect: "mysql"}}
	h := previewHandler(t, meta, NewMemoryContextStore())
	w := postPreview(t, h, `{"mode":"explain","provider":"test","connection_id":1,"database":"shop","sql":"SELECT 1"}`, claimsWithAction(ActionUse))
	if w.Code != http.StatusOK {
		t.Fatalf("explain without objects failed: %d %s", w.Code, w.Body.String())
	}
	var payload struct {
		Data PreviewResponse `json:"data"`
	}
	if err := decodeBody(w, &payload); err != nil {
		t.Fatalf("response invalid: %v", err)
	}
	if len(payload.Data.Warnings) == 0 || payload.Data.Dialect != "mysql" || payload.Data.ModelInput.Prompt != "" {
		t.Fatalf("missing degradation warning or wrong mode projection: %+v", payload.Data)
	}
	if payload.Data.ModelInput.SQL != "SELECT 1" || payload.Data.ModelInput.SQLSource != "full" {
		t.Fatalf("sql projection mismatch: %+v", payload.Data.ModelInput)
	}
}

func TestPreviewRejectsUnsupportedDialectAndBudget(t *testing.T) {
	meta := &fakeMetadata{schema: TargetSchema{Dialect: "redis"}}
	h := previewHandler(t, meta, NewMemoryContextStore())
	claims := claimsWithAction(ActionUse)
	body := `{"mode":"explain","provider":"test","connection_id":1,"database":"k","sql":"SELECT 1"}`
	if w := postPreview(t, h, body, claims); w.Code != http.StatusBadRequest {
		t.Fatalf("unsupported dialect accepted: %d", w.Code)
	}

	meta.schema = defaultSchema()
	tooLong := strings.Repeat("a", MaxSQLBytes+1)
	if w := postPreview(t, h, `{"mode":"explain","provider":"test","connection_id":1,"database":"orders","sql":"`+tooLong+`"}`, claims); w.Code != http.StatusBadRequest {
		t.Fatalf("oversized SQL accepted: %d", w.Code)
	}
	tooMany := make([]string, MaxObjects+1)
	for i := range tooMany {
		tooMany[i] = `{"database":"orders","schema":"public","table":"orders"}`
	}
	over := `{"mode":"generate","provider":"test","connection_id":1,"database":"orders","prompt":"x","objects":[` + strings.Join(tooMany, ",") + `]}`
	if w := postPreview(t, h, over, claims); w.Code != http.StatusBadRequest {
		t.Fatalf("too many objects accepted: %d", w.Code)
	}
}

func TestPreviewWithoutDependenciesIsUnavailable(t *testing.T) {
	upstream := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer upstream.Close()
	claims := claimsWithAction(ActionUse)

	// 未装配元数据适配器。
	h := New([]Provider{testProvider(upstream.URL + "/v1")}, WithContextStore(NewMemoryContextStore()))
	if w := postPreview(t, h, `{"mode":"explain","provider":"test","connection_id":1,"database":"orders","sql":"SELECT 1"}`, claims); w.Code != http.StatusServiceUnavailable {
		t.Fatalf("missing metadata dependency did not fail closed: %d", w.Code)
	}

	// 未装配上下文存储（例如未配置 Redis）。
	h = New([]Provider{testProvider(upstream.URL + "/v1")}, WithMetadata(&fakeMetadata{schema: defaultSchema()}))
	if w := postPreview(t, h, `{"mode":"explain","provider":"test","connection_id":1,"database":"orders","sql":"SELECT 1"}`, claims); w.Code != http.StatusServiceUnavailable {
		t.Fatalf("missing context store did not fail closed: %d", w.Code)
	}
}

// decodeBody 解析标准信封中的 data。
func decodeBody(w *httptest.ResponseRecorder, dst any) error {
	return json.Unmarshal(w.Body.Bytes(), dst)
}

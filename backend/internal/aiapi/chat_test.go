package aiapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/user/dbhub/internal/copilot"
)

// fakeConversations 内存仓储，用于验证流式对话落库行为。
type fakeConversations struct {
	mu        sync.Mutex
	convs     map[string]copilot.Conversation
	messages  []copilot.Message
	nextConv  int
	nextMsg   int
	autoTitle string
}

func newFakeConversations() *fakeConversations {
	return &fakeConversations{convs: map[string]copilot.Conversation{}}
}

func (f *fakeConversations) List(context.Context, *bool, string, int, int) ([]copilot.Conversation, int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := []copilot.Conversation{}
	for _, c := range f.convs {
		out = append(out, c)
	}
	return out, len(out), nil
}
func (f *fakeConversations) Create(_ context.Context, title string) (copilot.Conversation, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.nextConv++
	id := fmt.Sprintf("conv-%d", f.nextConv)
	if title == "" {
		title = "新对话"
	}
	c := copilot.Conversation{ID: id, Title: title, Version: 1}
	f.convs[id] = c
	return c, nil
}
func (f *fakeConversations) Get(_ context.Context, id string) (copilot.Conversation, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	c, ok := f.convs[id]
	if !ok {
		return copilot.Conversation{}, copilot.ErrConversationNotFound
	}
	return c, nil
}
func (f *fakeConversations) Update(context.Context, string, int64, *string, *bool) (copilot.Conversation, error) {
	return copilot.Conversation{}, copilot.ErrConversationNotFound
}
func (f *fakeConversations) SoftDelete(context.Context, string) error { return nil }
func (f *fakeConversations) AutoTitle(_ context.Context, id, title string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.autoTitle = title
	if c, ok := f.convs[id]; ok {
		c.Title = title
		f.convs[id] = c
	}
	return nil
}
func (f *fakeConversations) Messages(context.Context, string, int, int) ([]copilot.Message, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]copilot.Message{}, f.messages...), nil
}
func (f *fakeConversations) Message(_ context.Context, id string) (copilot.Message, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, m := range f.messages {
		if m.ID == id {
			return m, nil
		}
	}
	return copilot.Message{}, copilot.ErrMessageNotFound
}
func (f *fakeConversations) AppendMessage(_ context.Context, conversationID, role string, content json.RawMessage, status string, parentID *string, model *string, promptTokens, completionTokens *int) (copilot.Message, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.nextMsg++
	m := copilot.Message{
		ID: fmt.Sprintf("msg-%d", f.nextMsg), ConversationID: conversationID,
		Seq: f.nextMsg, Role: role, Content: content, Status: status,
		ParentMessageID: parentID, Model: model,
	}
	f.messages = append(f.messages, m)
	return m, nil
}
func (f *fakeConversations) UpdateMessage(_ context.Context, messageID string, content json.RawMessage, status string, promptTokens, completionTokens *int) (copilot.Message, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := range f.messages {
		if f.messages[i].ID == messageID {
			f.messages[i].Content = content
			f.messages[i].Status = status
			f.messages[i].PromptTokens = promptTokens
			f.messages[i].CompletionTokens = completionTokens
			return f.messages[i], nil
		}
	}
	return copilot.Message{}, copilot.ErrMessageNotFound
}
func (f *fakeConversations) History(context.Context, string, int) ([]copilot.Message, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := []copilot.Message{}
	for _, m := range f.messages {
		if m.Status != "streaming" {
			out = append(out, m)
		}
	}
	return out, nil
}

func (f *fakeConversations) UserMessageBefore(_ context.Context, conversationID string, seq int) (copilot.Message, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var found *copilot.Message
	for i := range f.messages {
		if f.messages[i].ConversationID == conversationID && f.messages[i].Role == "user" && f.messages[i].Seq < seq {
			message := f.messages[i]
			found = &message
		}
	}
	if found == nil {
		return copilot.Message{}, copilot.ErrMessageNotFound
	}
	return *found, nil
}

func TestChatStreamEmitsEventsAndPersists(t *testing.T) {
	content := `{"summary":"按分类统计","sql":"SELECT public.orders.id FROM public.orders","assumptions":[],"uncertainties":[],"references":[{"database":"orders","schema":"public","table":"orders"}],"warnings":[]}`
	upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		flusher := w.(http.Flusher)
		half := len(content) / 2
		for _, part := range []string{content[:half], content[half:]} {
			chunk, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"delta": map[string]string{"content": part}}}})
			fmt.Fprintf(w, "data: %s\n\n", chunk)
			flusher.Flush()
		}
		fmt.Fprint(w, "data: {\"usage\":{\"prompt_tokens\":50,\"completion_tokens\":20}}\n\ndata: [DONE]\n\n")
	}))
	defer upstream.Close()

	repo := newFakeConversations()
	meta := &fakeMetadata{schema: defaultSchema()}
	h := New([]Provider{testProvider(upstream.URL + "/v1")},
		WithMetadata(meta), WithValidator(&fakeValidator{}), WithContextStore(NewMemoryContextStore()))
	h.client = upstream.Client()
	h.SetConversations(repo)

	body := `{"request_id":"a993f1c5-90a2-4e0f-b916-5c19e731ea88","connection_id":1,"database":"orders","mode":"generate","prompt":"统计订单","objects":[{"database":"orders","schema":"public","table":"orders"}]}`
	r := httptest.NewRequest(http.MethodPost, "/api/v1/ai/chat/stream", strings.NewReader(body))
	r = r.WithContext(ctxWithClaims(claimsWithAction(ActionUse)))
	w := httptest.NewRecorder()
	h.ChatStream(w, r)

	if w.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
	raw := w.Body.String()
	for _, event := range []string{"event: meta", "event: delta", "event: result", "event: done"} {
		if !strings.Contains(raw, event) {
			t.Fatalf("missing %s in SSE output: %s", event, raw)
		}
	}
	if !strings.Contains(raw, `"status":"ready"`) {
		t.Fatalf("result not ready: %s", raw)
	}
	repo.mu.Lock()
	defer repo.mu.Unlock()
	if len(repo.messages) != 2 {
		t.Fatalf("expected user+assistant messages, got %d", len(repo.messages))
	}
	assistant := repo.messages[1]
	if assistant.Status != "complete" || assistant.PromptTokens == nil || *assistant.PromptTokens != 50 {
		t.Fatalf("assistant not persisted as complete: %+v", assistant)
	}
	if repo.autoTitle != "统计订单" {
		t.Fatalf("auto title not applied: %q", repo.autoTitle)
	}
	// 助手消息必须挂在本轮用户消息下，保证前端按轮次分组与版本切换。
	if assistant.ParentMessageID == nil || *assistant.ParentMessageID != repo.messages[0].ID {
		t.Fatalf("assistant not anchored to user message: %+v", assistant.ParentMessageID)
	}
}

// 模型失败时助手消息必须落为 failed 并发送 error 事件。
func TestChatStreamFailurePersistsFailedMessage(t *testing.T) {
	upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer upstream.Close()
	repo := newFakeConversations()
	h := New([]Provider{testProvider(upstream.URL + "/v1")},
		WithMetadata(&fakeMetadata{schema: defaultSchema()}), WithValidator(&fakeValidator{}))
	h.client = upstream.Client()
	h.SetConversations(repo)

	body := `{"request_id":"a993f1c5-90a2-4e0f-b916-5c19e731ea88","connection_id":1,"database":"orders","mode":"explain","prompt":"这段查询会不会全表扫描","sql":"SELECT 1"}`
	r := httptest.NewRequest(http.MethodPost, "/api/v1/ai/chat/stream", strings.NewReader(body))
	r = r.WithContext(ctxWithClaims(claimsWithAction(ActionUse)))
	w := httptest.NewRecorder()
	h.ChatStream(w, r)

	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "event: error") {
		t.Fatalf("expected SSE error event, got %d %s", w.Code, w.Body.String())
	}
	repo.mu.Lock()
	defer repo.mu.Unlock()
	if len(repo.messages) != 2 || repo.messages[1].Status != "failed" {
		t.Fatalf("failed message not persisted: %+v", repo.messages)
	}
	var userContent struct {
		Text     string `json:"text"`
		Question string `json:"question"`
	}
	if err := json.Unmarshal(repo.messages[0].Content, &userContent); err != nil {
		t.Fatalf("user content invalid: %v", err)
	}
	if userContent.Question != "这段查询会不会全表扫描" || userContent.Text != "这段查询会不会全表扫描" {
		t.Fatalf("question not kept in user message: %+v", userContent)
	}
}

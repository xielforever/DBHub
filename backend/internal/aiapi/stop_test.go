package aiapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/user/dbhub/internal/copilot"
)

func TestStopChatCancelsActiveStream(t *testing.T) {
	repo := newFakeConversations()
	h := New(nil)
	h.SetConversations(repo)
	msg, err := repo.AppendMessage(context.Background(), "conv-1", "assistant",
		json.RawMessage(`{"summary":"生成中"}`), "streaming", nil, nil, nil, nil)
	if err != nil {
		t.Fatalf("seed message: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	h.registerStream(msg.ID, cancel)

	r := httptest.NewRequest(http.MethodPost, "/api/v1/ai/chat/"+msg.ID+"/stop", nil)
	r.SetPathValue("message_id", msg.ID)
	r = r.WithContext(ctxWithClaims(claimsWithAction(ActionUse)))
	w := httptest.NewRecorder()
	h.StopChat(w, r)

	if w.Code != http.StatusOK {
		t.Fatalf("stop failed: %d %s", w.Code, w.Body.String())
	}
	if ctx.Err() == nil {
		t.Fatal("stream context not cancelled")
	}
	var payload struct {
		Data struct {
			Stopped bool `json:"stopped"`
		} `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &payload); err != nil || !payload.Data.Stopped {
		t.Fatalf("unexpected stop response: %s", w.Body.String())
	}
}

func TestStopChatWithoutActiveStream(t *testing.T) {
	repo := newFakeConversations()
	h := New(nil)
	h.SetConversations(repo)
	msg, _ := repo.AppendMessage(context.Background(), "conv-1", "assistant",
		json.RawMessage(`{"summary":"done"}`), "complete", nil, nil, nil, nil)

	r := httptest.NewRequest(http.MethodPost, "/api/v1/ai/chat/"+msg.ID+"/stop", nil)
	r.SetPathValue("message_id", msg.ID)
	r = r.WithContext(ctxWithClaims(claimsWithAction(ActionUse)))
	w := httptest.NewRecorder()
	h.StopChat(w, r)
	if w.Code != http.StatusOK || !containsAll(w.Body.String(), `"stopped":false`) {
		t.Fatalf("expected not-stopped response: %d %s", w.Code, w.Body.String())
	}
}

func TestStopChatUnknownMessage(t *testing.T) {
	repo := newFakeConversations()
	h := New(nil)
	h.SetConversations(repo)
	r := httptest.NewRequest(http.MethodPost, "/api/v1/ai/chat/missing/stop", nil)
	r.SetPathValue("message_id", "missing")
	r = r.WithContext(ctxWithClaims(claimsWithAction(ActionUse)))
	w := httptest.NewRecorder()
	h.StopChat(w, r)
	if w.Code != http.StatusNotFound {
		t.Fatalf("expected 404, got %d", w.Code)
	}
}

func containsAll(text string, parts ...string) bool {
	for _, part := range parts {
		if !contains(text, part) {
			return false
		}
	}
	return true
}

func contains(text, part string) bool {
	return len(part) == 0 || (len(text) >= len(part) && indexOf(text, part) >= 0)
}

func indexOf(text, part string) int {
	for i := 0; i+len(part) <= len(text); i++ {
		if text[i:i+len(part)] == part {
			return i
		}
	}
	return -1
}

var _ copilot.Repository = (*fakeConversations)(nil)

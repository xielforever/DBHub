package aiapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type fakeFeedback struct {
	messageID string
	action    string
	reason    string
	err       error
}

func (f *fakeFeedback) Feedback(_ context.Context, messageID, action, reason string) error {
	f.messageID, f.action, f.reason = messageID, action, reason
	return f.err
}

func TestFeedbackRecordsForOwnMessage(t *testing.T) {
	repo := newFakeConversations()
	message, err := repo.AppendMessage(context.Background(), "conv-1", "assistant",
		json.RawMessage(`{"summary":"done"}`), "complete", nil, nil, nil, nil)
	if err != nil {
		t.Fatalf("seed message: %v", err)
	}
	store := &fakeFeedback{}
	h := New(nil)
	h.SetConversations(repo)
	h.SetFeedback(store)

	body := `{"action":"thumbs_up","reason":"准确"}`
	r := httptest.NewRequest(http.MethodPost, "/api/v1/ai/messages/"+message.ID+"/feedback", strings.NewReader(body))
	r.SetPathValue("message_id", message.ID)
	r = r.WithContext(ctxWithClaims(claimsWithAction(ActionUse)))
	w := httptest.NewRecorder()
	h.Feedback(w, r)

	if w.Code != http.StatusOK {
		t.Fatalf("feedback failed: %d %s", w.Code, w.Body.String())
	}
	if store.messageID != message.ID || store.action != "thumbs_up" || store.reason != "准确" {
		t.Fatalf("unexpected feedback: %+v", store)
	}
}

func TestFeedbackRejectsUnknownAction(t *testing.T) {
	repo := newFakeConversations()
	message, _ := repo.AppendMessage(context.Background(), "conv-1", "assistant",
		json.RawMessage(`{"summary":"done"}`), "complete", nil, nil, nil, nil)
	h := New(nil)
	h.SetConversations(repo)
	h.SetFeedback(&fakeFeedback{})

	body := `{"action":"like"}`
	r := httptest.NewRequest(http.MethodPost, "/api/v1/ai/messages/"+message.ID+"/feedback", strings.NewReader(body))
	r.SetPathValue("message_id", message.ID)
	r = r.WithContext(ctxWithClaims(claimsWithAction(ActionUse)))
	w := httptest.NewRecorder()
	h.Feedback(w, r)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d", w.Code)
	}
}

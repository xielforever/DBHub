package db

import (
	"context"
	"testing"

	"github.com/user/dbhub/internal/auth"
	"github.com/user/dbhub/internal/iam"
)

// boundWorkspaceContext 必须把当前工作空间写入绑定后的 claims，
// 否则依赖 claims.WorkspaceID 的业务处理器（如数据库 Copilot）会误判空间不可用。
func TestBoundWorkspaceContextCarriesWorkspaceID(t *testing.T) {
	claims := &auth.Claims{Subject: 7, Role: "developer"}
	ctx := auth.WithClaims(context.Background(), claims)
	workspace := &Workspace{
		ID:           42,
		Role:         "developer",
		Capabilities: []string{"report_review"},
		IAM:          &iam.Snapshot{Subject: 7, WorkspaceID: 42, Actions: []string{"ai.use"}},
		Version:      3,
	}
	bound, err := boundWorkspaceContext(ctx, workspace)
	if err != nil {
		t.Fatalf("bind failed: %v", err)
	}
	got, ok := auth.ClaimsFromContext(bound)
	if !ok || got == nil {
		t.Fatal("bound context lost claims")
	}
	if got.WorkspaceID != 42 {
		t.Fatalf("claims.WorkspaceID = %d, want 42", got.WorkspaceID)
	}
	// 原 claims 不能被就地修改，避免跨请求泄漏工作空间。
	if claims.WorkspaceID != 0 {
		t.Fatalf("original claims mutated: %d", claims.WorkspaceID)
	}
	if got.Role != "developer" || len(got.Capabilities) != 1 || got.IAM == nil {
		t.Fatalf("bound claims not derived from workspace: %+v", got)
	}
}

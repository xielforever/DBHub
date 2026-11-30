package iam

import (
	"slices"
	"testing"
)

// 该测试把数据库 Copilot 的安全关键登记固化下来：许可存在且不授予旧角色、
// 四个接口都由 ai.use 保护、旧自由文本入口不再登记。
func TestCopilotRegistration(t *testing.T) {
	catalog := ReadCatalog()
	var cap *Capability
	for i := range catalog.Capabilities {
		if catalog.Capabilities[i].ID == "ai.use" {
			cap = &catalog.Capabilities[i]
			break
		}
	}
	if cap == nil {
		t.Fatal("ai.use 未登记到 IAM 目录")
	}
	if cap.Scope != "workspace" {
		t.Fatalf("ai.use scope = %q", cap.Scope)
	}
	if cap.State != "planned" {
		t.Fatalf("ai.use state = %q，应为 planned 以避免旧路径按 legacy 授予", cap.State)
	}
	if len(cap.LegacyRoles) != 0 || len(cap.LegacyCapabilities) != 0 {
		t.Fatalf("ai.use 不得自动授予旧角色或旧职责: roles=%v caps=%v", cap.LegacyRoles, cap.LegacyCapabilities)
	}
	for _, dep := range []string{"query.read", "catalog.metadata"} {
		if !slices.Contains(cap.Dependencies, dep) {
			t.Fatalf("ai.use 缺少依赖 %s", dep)
		}
	}

	for _, pattern := range []string{
		"GET /api/v1/ai/status",
		"POST /api/v1/ai/sql/previews",
		"POST /api/v1/ai/sql/completions",
		"GET /api/v1/ai/sql/completions/{request_id}",
	} {
		rule := Rule(pattern)
		if !rule.Known {
			t.Fatalf("%s 未登记", pattern)
		}
		if rule.Scope != "workspace" {
			t.Fatalf("%s scope = %q", pattern, rule.Scope)
		}
		if !slices.Equal(rule.Any, []string{"ai.use"}) {
			t.Fatalf("%s 必须只由 ai.use 保护，实际 %v", pattern, rule.Any)
		}
	}

	// 旧自由文本协议必须彻底退场，不能作为绕过预览与校验的入口。
	if Rule("POST /api/v1/ai/complete").Known {
		t.Fatal("/ai/complete 仍然登记为可用路由")
	}
	if slices.Contains(RegisteredPatterns(), "POST /api/v1/ai/complete") {
		t.Fatal("/ai/complete 仍在已注册模式列表中")
	}
}

// 旧角色不得因 ai.use 的引入而获得额外动作。
func TestCopilotNotGrantedToLegacyRoles(t *testing.T) {
	for _, role := range []string{"admin", "developer", "readonly"} {
		if LegacyCapabilityAllowed(role, nil, "ai.use") {
			t.Fatalf("旧角色 %s 被自动授予 ai.use", role)
		}
	}
	for _, name := range []string{"report_review", "datasource_manage", "audit_view", "operation_review"} {
		if LegacyCapabilityAllowed("admin", []string{name}, "ai.use") {
			t.Fatalf("旧职责 %s 被当作 ai.use 授予来源", name)
		}
	}
}

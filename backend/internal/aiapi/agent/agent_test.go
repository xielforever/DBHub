package agent

import (
	"context"
	"strings"
	"testing"
)

type stubClassifier struct {
	plan Plan
	err  error
	got  string
}

func (s *stubClassifier) Classify(_ context.Context, question string, _ []string, _ []string) (Plan, error) {
	s.got = question
	return s.plan, s.err
}

func TestRouteExplicitIntent(t *testing.T) {
	signals := Signals{EditorSQL: "SELECT 1", ErrorMessage: "1142"}
	for explicit, want := range map[string]Intent{
		"fix": IntentFixSQL, "explain": IntentExplainSQL,
		"optimize": IntentOptimize, "generate": IntentCreateSQL,
	} {
		plan := Route(context.Background(), explicit, signals, nil, nil)
		if plan.Intent != want || !plan.Explicit {
			t.Fatalf("%s: got %+v", explicit, plan)
		}
	}
}

func TestRouteRules(t *testing.T) {
	if plan := Route(context.Background(), "", Signals{EditorSQL: "SELECT 1", ErrorMessage: "1142"}, nil, nil); plan.Intent != IntentFixSQL {
		t.Fatalf("error signal should route fix: %+v", plan)
	}
	if plan := Route(context.Background(), "", Signals{EditorSQL: "SELECT 1", ExplainPlan: "type=ALL"}, nil, nil); plan.Intent != IntentOptimize {
		t.Fatalf("plan should route optimize: %+v", plan)
	}
	if plan := Route(context.Background(), "", Signals{EditorSQL: "SELECT 1"}, nil, nil); plan.Intent != IntentExplainSQL {
		t.Fatalf("empty question with sql should route explain: %+v", plan)
	}
	signals := Signals{Question: "结果为什么是空的", EditorSQL: "SELECT 1", ResultKnown: true}
	if plan := Route(context.Background(), "", signals, nil, nil); plan.Intent != IntentReadResult {
		t.Fatalf("result question should route read_result: %+v", plan)
	}
}

func TestRouteSQLLikeQuestion(t *testing.T) {
	explain := Route(context.Background(), "", Signals{Question: "这段查询会不会全表扫描？", EditorSQL: "SELECT 1"}, nil, nil)
	if explain.Intent != IntentExplainSQL || len(explain.Sources) == 0 {
		t.Fatalf("sql-like question should route explain: %+v", explain)
	}
	optimize := Route(context.Background(), "", Signals{Question: "这个查询怎么优化，为什么慢", EditorSQL: "SELECT 1"}, nil, nil)
	if optimize.Intent != IntentOptimize {
		t.Fatalf("performance question should route optimize: %+v", optimize)
	}
}

func TestRouteFallsBackToClassifierAndChat(t *testing.T) {
	classifier := &stubClassifier{plan: Plan{Intent: IntentCreateSQL, Sources: []string{SourceSchema}}}
	plan := Route(context.Background(), "", Signals{Question: "帮我写个查询"}, classifier, nil)
	if plan.Intent != IntentCreateSQL || classifier.got != "帮我写个查询" {
		t.Fatalf("classifier not used: %+v", plan)
	}
	if fallback := Route(context.Background(), "", Signals{Question: "你好"}, nil, nil); fallback.Intent != IntentChat {
		t.Fatalf("expected chat fallback: %+v", fallback)
	}
}

func TestResolvePrefersSelection(t *testing.T) {
	resolved := Resolve(ResolveInput{
		Plan: Plan{Intent: IntentExplainSQL, Sources: []string{SourceEditorSelection}},
		Snapshot: Snapshot{
			Dialect: "mysql", Database: "mysql",
			EditorSQL: "SELECT 1;", Selection: "SELECT 2;",
		},
	})
	if resolved.SQL != "SELECT 2;" {
		t.Fatalf("selection should win: %+v", resolved)
	}
}

func TestResolveReattachReasons(t *testing.T) {
	snap := Snapshot{Dialect: "mysql", Database: "mysql", EditorSQL: "SELECT 1"}
	resolved := Resolve(ResolveInput{
		Plan:     Plan{Intent: IntentCreateSQL, Sources: []string{SourceSchema}},
		Snapshot: snap, LastEditorHash: Hash("SELECT 0"), LastTarget: "postgres/orders",
	})
	joined := strings.Join(resolved.Reasons, ",")
	for _, want := range []string{"editor_changed", "target_switched", "missing_entities"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("missing reason %s: %v", want, resolved.Reasons)
		}
	}
}

func TestResolveBudgetDropsLowPrioritySources(t *testing.T) {
	long := strings.Repeat("x", 6000)
	resolved := Resolve(ResolveInput{
		Plan: Plan{Intent: IntentFixSQL, Sources: []string{SourceEditorFull, SourceError, SourceResultSample}},
		Snapshot: Snapshot{
			Dialect: "mysql", Database: "mysql",
			EditorSQL: "SELECT 1", ErrorMessage: long, ResultSample: long,
		},
		BudgetBytes: 3000,
	})
	if !resolved.Truncated {
		t.Fatalf("expected truncation: %+v", resolved)
	}
	for _, source := range resolved.Sources {
		if source == SourceResultSample {
			t.Fatalf("lowest priority source should be dropped: %+v", resolved.Sources)
		}
	}
}

package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	agentpkg "github.com/multica-ai/multica/server/pkg/agent"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func TestIsValidThinkingToken(t *testing.T) {
	valid := []string{"", "low", "medium", "high", "xhigh", "max", "off", "minimal", "default", "high_v2"}
	for _, v := range valid {
		if !agentpkg.IsValidThinkingToken(v) {
			t.Errorf("IsValidThinkingToken(%q) = false, want true", v)
		}
	}

	invalid := []string{"high; rm -rf", "foo bar", "-high", "high\nlow", "a/b"}
	for _, v := range invalid {
		if agentpkg.IsValidThinkingToken(v) {
			t.Errorf("IsValidThinkingToken(%q) = true, want false", v)
		}
	}
}

func TestValidateIssueThinkingLevel_UnboundAndSyntax(t *testing.T) {
	h := &Handler{}
	ctx := context.Background()

	// Nil and empty clear the override.
	for _, in := range []*string{nil, strPtr(""), strPtr("   ")} {
		got, status, msg := h.validateIssueThinkingLevel(ctx, in, pgtype.Text{}, pgtype.UUID{})
		if status != 0 || msg != "" {
			t.Fatalf("input %v: got status=%d msg=%q, want 0", in, status, msg)
		}
		if got.Valid {
			t.Fatalf("input %v: got Valid=true (%q), want Valid=false", in, got.String)
		}
	}

	// Malformed token is always rejected with 400.
	_, status, _ := h.validateIssueThinkingLevel(ctx, strPtr("high; bad"), pgtype.Text{}, pgtype.UUID{})
	if status != http.StatusBadRequest {
		t.Fatalf("malformed token: got status=%d, want %d", status, http.StatusBadRequest)
	}

	// Unassigned / member / squad accept any syntactically valid token.
	for _, assigneeType := range []pgtype.Text{
		{Valid: false},
		{String: "member", Valid: true},
		{String: "squad", Valid: true},
	} {
		got, status, msg := h.validateIssueThinkingLevel(ctx, strPtr("xhigh"), assigneeType, pgtype.UUID{})
		if status != 0 || msg != "" {
			t.Fatalf("assigneeType=%v: got status=%d msg=%q, want 0", assigneeType, status, msg)
		}
		if !got.Valid || got.String != "xhigh" {
			t.Fatalf("assigneeType=%v: got %+v, want valid xhigh", assigneeType, got)
		}
	}
}

func TestResolveIssueThinkingOverride(t *testing.T) {
	h := &Handler{}
	ctx := context.Background()

	tests := []struct {
		name          string
		provider      string
		agentThinking string
		issueThinking pgtype.Text
		wantLevel     string
		wantApplied   bool
	}{
		{
			name:          "empty issue override preserves agent default",
			provider:      "claude",
			agentThinking: "medium",
			issueThinking: pgtype.Text{Valid: false},
			wantLevel:     "medium",
			wantApplied:   false,
		},
		{
			name:          "supported issue override replaces agent default on claude",
			provider:      "claude",
			agentThinking: "low",
			issueThinking: pgtype.Text{String: "max", Valid: true},
			wantLevel:     "max",
			wantApplied:   true,
		},
		{
			name:          "supported issue override replaces empty agent default on codex",
			provider:      "codex",
			agentThinking: "",
			issueThinking: pgtype.Text{String: "xhigh", Valid: true},
			wantLevel:     "xhigh",
			wantApplied:   true,
		},
		{
			name:          "unsupported provider falls back to agent default",
			provider:      "cursor",
			agentThinking: "high",
			issueThinking: pgtype.Text{String: "max", Valid: true},
			wantLevel:     "high",
			wantApplied:   false,
		},
		{
			name:          "unknown provider token falls back to agent default",
			provider:      "claude",
			agentThinking: "medium",
			issueThinking: pgtype.Text{String: "minimal", Valid: true},
			wantLevel:     "medium",
			wantApplied:   false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			rt := db.AgentRuntime{Provider: tc.provider}
			got, applied := h.resolveIssueThinkingOverride(ctx, rt, tc.agentThinking, tc.issueThinking)
			if got != tc.wantLevel || applied != tc.wantApplied {
				t.Errorf("resolveIssueThinkingOverride(%q, %q, %+v) = (%q, %v), want (%q, %v)",
					tc.provider, tc.agentThinking, tc.issueThinking, got, applied, tc.wantLevel, tc.wantApplied)
			}
		})
	}
}

func TestRefreshUntouchedNullableIssueParams_PreservesThinkingLevel(t *testing.T) {
	current := db.Issue{
		ThinkingLevel: pgtype.Text{String: "high", Valid: true},
	}

	// Untouched thinking_level is preserved from current.
	params := db.UpdateIssueParams{}
	refreshUntouchedNullableIssueParams(&params, current, map[string]json.RawMessage{
		"title": json.RawMessage(`"New title"`),
	})
	if !params.ThinkingLevel.Valid || params.ThinkingLevel.String != "high" {
		t.Fatalf("untouched thinking_level: got %+v, want high", params.ThinkingLevel)
	}

	// Explicitly touched thinking_level (e.g. cleared to null) is not overwritten.
	paramsCleared := db.UpdateIssueParams{
		ThinkingLevel: pgtype.Text{Valid: false},
	}
	refreshUntouchedNullableIssueParams(&paramsCleared, current, map[string]json.RawMessage{
		"thinking_level": json.RawMessage(`null`),
	})
	if paramsCleared.ThinkingLevel.Valid {
		t.Fatalf("cleared thinking_level was overwritten: got %+v", paramsCleared.ThinkingLevel)
	}
}

func TestIssueResponseMappers_ThinkingLevel(t *testing.T) {
	tl := pgtype.Text{String: "high", Valid: true}

	r1 := issueToResponse(db.Issue{ThinkingLevel: tl}, "MUL")
	if r1.ThinkingLevel == nil || *r1.ThinkingLevel != "high" {
		t.Errorf("issueToResponse ThinkingLevel = %v, want high", r1.ThinkingLevel)
	}

	r2 := issueListRowToResponse(db.ListIssuesRow{ThinkingLevel: tl}, "MUL")
	if r2.ThinkingLevel == nil || *r2.ThinkingLevel != "high" {
		t.Errorf("issueListRowToResponse ThinkingLevel = %v, want high", r2.ThinkingLevel)
	}

	r3 := openIssueRowToResponse(db.ListOpenIssuesRow{ThinkingLevel: tl}, "MUL")
	if r3.ThinkingLevel == nil || *r3.ThinkingLevel != "high" {
		t.Errorf("openIssueRowToResponse ThinkingLevel = %v, want high", r3.ThinkingLevel)
	}
}

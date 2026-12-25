package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

func decisionTestCmd() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Flags().String("owner", "", "")
	cmd.Flags().String("kind", "go_nogo", "")
	cmd.Flags().StringArray("option", nil, "")
	cmd.Flags().String("questions-file", "", "")
	cmd.Flags().String("question", "", "")
	cmd.Flags().String("question-file", "", "")
	cmd.Flags().String("output", "json", "")
	cmd.Flags().String("context", "", "")
	cmd.Flags().String("recommendation", "", "")
	cmd.Flags().String("recommended-choice", "", "")
	cmd.Flags().String("consequences", "", "")
	return cmd
}

func TestRunIssueDecisionRequest(t *testing.T) {
	var body map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /api/issues/" + testIssueUUID:
			_ = json.NewEncoder(w).Encode(map[string]string{"id": testIssueUUID, "identifier": "TEST-1", "title": "Ship"})
		case "POST /api/issues/" + testIssueUUID + "/decision":
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Error(err)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "decision-1", "state": "pending", "owner_id": "member-1", "question": body["question"], "options": body["options"]})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	t.Setenv("MULTICA_SERVER_URL", srv.URL)
	t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
	t.Setenv("MULTICA_TOKEN", "test-token")
	cmd := decisionTestCmd()
	_ = cmd.Flags().Set("question", "  Proceed?  ")
	_ = cmd.Flags().Set("owner", "member-1")
	_ = cmd.Flags().Set("context", "Staging only")
	_ = cmd.Flags().Set("recommendation", "Go")
	_ = cmd.Flags().Set("consequences", "No production access")
	out, err := captureStdout(t, func() error { return runIssueDecisionRequest(cmd, []string{testIssueUUID}) })
	if err != nil {
		t.Fatal(err)
	}
	if body["question"] != "Proceed?" || body["kind"] != "go_nogo" || body["owner_id"] != "member-1" || !strings.Contains(out, "decision-1") {
		t.Fatalf("body=%v output=%s", body, out)
	}
	if body["context"] != "Staging only" || body["recommendation"] != "Go" || body["consequences"] != "No production access" {
		t.Fatalf("missing context: %v", body)
	}
	if err := cmd.ParseFlags([]string{"--kind", "choice", "--option", "Pilot, internal", "--option", "Wait"}); err != nil {
		t.Fatal(err)
	}
	out, err = captureStdout(t, func() error { return runIssueDecisionRequest(cmd, []string{testIssueUUID}) })
	var result struct{ Options []string }
	if err != nil || json.Unmarshal([]byte(out), &result) != nil || len(result.Options) != 2 || result.Options[0] != "Pilot, internal" || result.Options[1] != "Wait" {
		t.Fatalf("choice flags: %v %s", err, out)
	}
}

func TestRunIssueDecisionRequestValidatesBeforeSending(t *testing.T) {
	for _, kind := range []string{"go_nogo", "future", "form"} {
		cmd := decisionTestCmd()
		_ = cmd.Flags().Set("kind", kind)
		if kind == "future" || kind == "form" {
			_ = cmd.Flags().Set("question", "Q")
		}
		if err := runIssueDecisionRequest(cmd, []string{testIssueUUID}); err == nil {
			t.Fatalf("invalid request accepted for kind=%s", kind)
		}
	}
}

func TestRunIssueDecisionRequestFormQuestionsFile(t *testing.T) {
	tmp := t.TempDir()
	origDir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(tmp); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(origDir) })

	qPath := filepath.Join(tmp, "questions.json")
	payload := `[{"id":"relay","title":"Escalation policy","options":[{"label":"Auto-advance","description":"After 4h","recommended":true},{"label":"Manual"}]}]`
	if err := os.WriteFile(qPath, []byte(payload), 0o600); err != nil {
		t.Fatal(err)
	}

	var body map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /api/issues/" + testIssueUUID:
			_ = json.NewEncoder(w).Encode(map[string]string{"id": testIssueUUID, "identifier": "TEST-1", "title": "Ship"})
		case "POST /api/issues/" + testIssueUUID + "/decision":
			_ = json.NewDecoder(r.Body).Decode(&body)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id": "decision-form-1", "state": "pending", "owner_id": "member-1",
				"question": body["question"], "questions": body["questions"],
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	t.Setenv("MULTICA_SERVER_URL", srv.URL)
	t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
	t.Setenv("MULTICA_TOKEN", "test-token")

	cmd := decisionTestCmd()
	_ = cmd.Flags().Set("owner", "member-1")
	_ = cmd.Flags().Set("kind", "form")
	_ = cmd.Flags().Set("question", "Confirm rollout defaults")
	_ = cmd.Flags().Set("questions-file", "questions.json")
	out, err := captureStdout(t, func() error { return runIssueDecisionRequest(cmd, []string{testIssueUUID}) })
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if body["kind"] != "form" || !strings.Contains(out, "decision-form-1") || !strings.Contains(out, "Auto-advance") {
		t.Fatalf("unexpected form request/response: body=%v out=%s", body, out)
	}
}

func decisionWithdrawTestCmd() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Flags().String("reason", "", "")
	cmd.Flags().String("source-comment", "", "")
	cmd.Flags().String("decision-id", "", "")
	cmd.Flags().String("output", "json", "")
	return cmd
}

func TestRunIssueDecisionWithdraw(t *testing.T) {
	var body map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /api/issues/" + testIssueUUID:
			_ = json.NewEncoder(w).Encode(map[string]string{"id": testIssueUUID, "identifier": "TEST-1", "title": "Ship"})
		case "POST /api/issues/" + testIssueUUID + "/decision/withdraw":
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Error(err)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id": "decision-1", "state": "withdrawn", "note": body["reason"],
				"source_comment_id": body["source_comment_id"],
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	t.Setenv("MULTICA_SERVER_URL", srv.URL)
	t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
	t.Setenv("MULTICA_TOKEN", "test-token")
	cmd := decisionWithdrawTestCmd()
	_ = cmd.Flags().Set("reason", "  Answered in issue thread  ")
	_ = cmd.Flags().Set("source-comment", "comment-123")
	out, err := captureStdout(t, func() error { return runIssueDecisionWithdraw(cmd, []string{testIssueUUID}) })
	if err != nil {
		t.Fatal(err)
	}
	if body["reason"] != "Answered in issue thread" || body["source_comment_id"] != "comment-123" || !strings.Contains(out, "withdrawn") {
		t.Fatalf("body=%v output=%s", body, out)
	}
}

func TestRunIssueDecisionWithdrawValidatesReason(t *testing.T) {
	cmd := decisionWithdrawTestCmd()
	_ = cmd.Flags().Set("reason", "   ")
	if err := runIssueDecisionWithdraw(cmd, []string{testIssueUUID}); err == nil {
		t.Fatal("blank reason accepted")
	}
}

func decisionReviewTestCmd() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Flags().String("choice", "", "")
	cmd.Flags().String("reasoning", "", "")
	cmd.Flags().String("decision-id", "", "")
	cmd.Flags().String("review-id", "", "")
	cmd.Flags().String("output", "json", "")
	return cmd
}

func TestRunIssueDecisionReview(t *testing.T) {
	var body map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /api/issues/" + testIssueUUID:
			_ = json.NewEncoder(w).Encode(map[string]string{"id": testIssueUUID, "identifier": "TEST-1", "title": "Ship"})
		case "POST /api/issues/" + testIssueUUID + "/decision/review":
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Error(err)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id": "decision-1", "state": "answered", "review_id": body["review_id"], "review_state": "agreed",
				"answer": body["choice"], "reviewer_choice": body["choice"],
				"trigger_outcomes": []map[string]string{
					{"target_type": "agent", "target_id": "agent-1", "status": "blocked", "reason_code": "target_unavailable"},
				},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	t.Setenv("MULTICA_SERVER_URL", srv.URL)
	t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
	t.Setenv("MULTICA_TOKEN", "test-token")
	cmd := decisionReviewTestCmd()
	_ = cmd.Flags().Set("choice", "  go  ")
	_ = cmd.Flags().Set("reasoning", "  Staging checks look solid.  ")
	_ = cmd.Flags().Set("decision-id", "decision-1")
	_ = cmd.Flags().Set("review-id", "review-1")
	out, err := captureStdout(t, func() error { return runIssueDecisionReview(cmd, []string{testIssueUUID}) })
	if err != nil {
		t.Fatal(err)
	}
	if body["choice"] != "go" || body["reasoning"] != "Staging checks look solid." || body["decision_id"] != "decision-1" || body["review_id"] != "review-1" {
		t.Fatalf("unexpected body=%v", body)
	}
	if !strings.Contains(out, "agreed") || !strings.Contains(out, "trigger_outcomes") || !strings.Contains(out, "target_unavailable") {
		t.Fatalf("expected trigger_outcomes preserved in JSON output, got: %s", out)
	}
}

func TestRunIssueDecisionReviewRequiresDecisionAndReviewIDs(t *testing.T) {
	cmd := decisionReviewTestCmd()
	_ = cmd.Flags().Set("choice", "go")
	_ = cmd.Flags().Set("reasoning", "Looks good")
	if err := runIssueDecisionReview(cmd, []string{testIssueUUID}); err == nil {
		t.Fatal("missing decision-id should fail")
	}
	_ = cmd.Flags().Set("decision-id", "decision-1")
	if err := runIssueDecisionReview(cmd, []string{testIssueUUID}); err == nil {
		t.Fatal("missing review-id should fail")
	}
}

package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

func decisionTestCmd() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Flags().String("owner", "", "")
	cmd.Flags().String("kind", "go_nogo", "")
	cmd.Flags().StringArray("option", nil, "")
	cmd.Flags().String("question", "", "")
	cmd.Flags().String("question-file", "", "")
	cmd.Flags().String("output", "json", "")
	cmd.Flags().String("context", "", "")
	cmd.Flags().String("recommendation", "", "")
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
	for _, kind := range []string{"go_nogo", "future"} {
		cmd := decisionTestCmd()
		_ = cmd.Flags().Set("kind", kind)
		if kind == "future" {
			_ = cmd.Flags().Set("question", "Q")
		}
		if err := runIssueDecisionRequest(cmd, []string{testIssueUUID}); err == nil {
			t.Fatal("invalid request accepted")
		}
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

package handler

import (
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/testutil"
)

func decisionRequest(method, issueID, suffix string, body any) *http.Request {
	return testutil.WithURLParams(newRequest(method, "/api/issues/"+issueID+"/decision"+suffix, body), "id", issueID)
}

func requestTestDecision(t *testing.T, issueID, kind string) DecisionResponse {
	t.Helper()
	var decision DecisionResponse
	testutil.Call(t, testHandler.CreateIssueDecision, decisionRequest(http.MethodPost, issueID, "", map[string]any{
		"question": " Proceed? ", "kind": kind,
	})).Want(http.StatusCreated).JSON(&decision)
	return decision
}

func TestDecisionRoundTripAndSingleResponse(t *testing.T) {
	for _, kind := range []string{"go_nogo", "input"} {
		t.Run(kind, func(t *testing.T) {
			issueID := dbfx.Issue(t, "Decision round trip", testutil.Cols{"status": "blocked",
				"metadata": testutil.Raw(`'{"pipeline_status":"waiting"}'::jsonb`)})
			decision := requestTestDecision(t, issueID, kind)
			if decision.OwnerID != testUserID || decision.Question != "Proceed?" || decision.State != "pending" {
				t.Fatalf("unexpected decision: %+v", decision)
			}
			var page struct {
				Items []DecisionResponse `json:"items"`
			}
			testutil.Call(t, inboxWorkspaceHandler(testHandler.ListMyDecisions),
				inboxRequest(http.MethodGet, "/api/decisions", testWorkspaceID)).Want(http.StatusOK).JSON(&page)
			found := false
			for _, item := range page.Items {
				if item.ID == decision.ID {
					found = true
				}
			}
			if !found {
				t.Fatal("pending decision missing from owner list")
			}
			answer := "go"
			if kind == "input" {
				answer = "Use option B"
			}
			body := map[string]string{"decision_id": decision.ID, "answer": answer, "note": "Scope unchanged"}
			var response DecisionResponse
			testutil.Call(t, testHandler.RespondToIssueDecision, decisionRequest(http.MethodPost, issueID, "/respond", body)).
				Want(http.StatusOK).JSON(&response)
			if response.State != "answered" || response.Answer != answer || response.RespondedAt == "" {
				t.Fatalf("response not persisted: %+v", response)
			}
			testutil.Call(t, testHandler.RespondToIssueDecision, decisionRequest(http.MethodPost, issueID, "/respond", body)).
				Want(http.StatusConflict)
			issue, err := testHandler.Queries.GetIssue(t.Context(), parseUUID(issueID))
			if err != nil {
				t.Fatal(err)
			}
			if issue.Status != "blocked" || parseIssueMetadata(issue.Metadata)["pipeline_status"] != "waiting" {
				t.Fatal("decision changed status or unrelated metadata")
			}
			testutil.Call(t, testHandler.CreateIssueDecision, decisionRequest(http.MethodPost, issueID, "", map[string]string{
				"question": "Again?", "kind": kind,
			})).Want(http.StatusConflict)
		})
	}
}

func TestDecisionRejectsWrongOwnerAgentAndStaleRequest(t *testing.T) {
	issueID := dbfx.Issue(t, "Decision authorization")
	decision := requestTestDecision(t, issueID, "go_nogo")
	body := map[string]string{"decision_id": decision.ID, "answer": "go"}
	req := decisionRequest(http.MethodPost, issueID, "/respond", body)
	for _, source := range []string{"task_token", "cloud_pat"} {
		req.Header.Set("X-Actor-Source", source)
		req.Header.Set("X-Agent-ID", uuid.NewString())
		testutil.Call(t, testHandler.RespondToIssueDecision, req).Want(http.StatusForbidden)
	}

	otherUser := dbfx.User(t, "Other decision member", "decision-"+uuid.NewString()+"@example.test")
	dbfx.Member(t, testWorkspaceID, otherUser, "member")
	req = decisionRequest(http.MethodPost, issueID, "/respond", body)
	req.Header.Set("X-User-ID", otherUser)
	testutil.Call(t, testHandler.RespondToIssueDecision, req).Want(http.StatusForbidden)
	body["decision_id"] = "stale"
	testutil.Call(t, testHandler.RespondToIssueDecision, decisionRequest(http.MethodPost, issueID, "/respond", body)).Want(http.StatusConflict)
	for _, answer := range []string{"yes", ""} {
		body["decision_id"], body["answer"] = decision.ID, answer
		testutil.Call(t, testHandler.RespondToIssueDecision, decisionRequest(http.MethodPost, issueID, "/respond", body)).Want(http.StatusBadRequest)
	}
	for _, method := range []string{http.MethodPut, http.MethodDelete} {
		handler := testHandler.SetIssueMetadataKey
		if method == http.MethodDelete {
			handler = testHandler.DeleteIssueMetadataKey
		}
		testutil.Call(t, handler, mutationRequest(method, issueID, "decision.state", map[string]string{"value": "answered"})).Want(http.StatusBadRequest)
	}
}

func TestDecisionConcurrentResponsesCommitExactlyOnce(t *testing.T) {
	issueID := dbfx.Issue(t, "Concurrent decision")
	decision := requestTestDecision(t, issueID, "go_nogo")
	var wg sync.WaitGroup
	codes := make(chan int, 2)
	for _, answer := range []string{"go", "no_go"} {
		wg.Go(func() {
			result := testutil.Call(t, testHandler.RespondToIssueDecision, decisionRequest(http.MethodPost, issueID, "/respond",
				map[string]string{"decision_id": decision.ID, "answer": answer}))
			codes <- result.Code
		})
	}
	wg.Wait()
	close(codes)
	var success, conflict int
	for code := range codes {
		switch code {
		case http.StatusOK:
			success++
		case http.StatusConflict:
			conflict++
		default:
			t.Fatalf("unexpected status: %d", code)
		}
	}
	if success != 1 || conflict != 1 {
		t.Fatalf("success=%d conflict=%d", success, conflict)
	}
}

func TestDecisionValidationAndWorkspaceIsolation(t *testing.T) {
	issueID := dbfx.Issue(t, "Decision validation")
	for _, body := range []map[string]string{
		{"question": "", "kind": "input"}, {"question": "Q", "kind": "future"},
		{"question": strings.Repeat("x", 2001), "kind": "input"},
		{"question": "Q", "kind": "input", "owner_id": "invalid"},
		{"question": "Q", "kind": "input", "owner_id": uuid.NewString()},
	} {
		testutil.Call(t, testHandler.CreateIssueDecision, decisionRequest(http.MethodPost, issueID, "", body)).Want(http.StatusBadRequest)
	}

	requestTestDecision(t, issueID, "input")
	otherWS := dbfx.Workspace(t, "Other decision workspace", "decision-"+uuid.NewString())
	dbfx.Member(t, otherWS, testUserID, "owner")
	var page struct {
		Items []json.RawMessage `json:"items"`
	}
	testutil.Call(t, inboxWorkspaceHandler(testHandler.ListMyDecisions),
		inboxRequest(http.MethodGet, "/api/decisions", otherWS)).Want(http.StatusOK).JSON(&page)
	if len(page.Items) != 0 {
		t.Fatal("decisions leaked across workspaces")
	}
}

func TestDecisionPaginationAndInputValidation(t *testing.T) {
	workspaceID := dbfx.Workspace(t, "Decision pagination", "decisions-"+uuid.NewString())
	dbfx.Member(t, workspaceID, testUserID, "owner")
	for i := 0; i < 51; i++ {
		metadata, err := json.Marshal(map[string]string{
			"decision.id": uuid.NewString(), "decision.owner_id": testUserID,
			"decision.question": "Proceed?", "decision.kind": "input", "decision.state": "pending",
		})
		if err != nil {
			t.Fatal(err)
		}
		dbfx.Issue(t, "Paged decision", testutil.Cols{
			"workspace_id": workspaceID, "metadata": string(metadata),
		})
	}
	var first, second struct {
		Items      []DecisionResponse `json:"items"`
		NextCursor string             `json:"next_cursor"`
	}
	testutil.Call(t, inboxWorkspaceHandler(testHandler.ListMyDecisions),
		inboxRequest(http.MethodGet, "/api/decisions", workspaceID)).Want(http.StatusOK).JSON(&first)
	if len(first.Items) != 50 || first.NextCursor == "" {
		t.Fatalf("first page: %+v", first)
	}
	testutil.Call(t, inboxWorkspaceHandler(testHandler.ListMyDecisions),
		inboxRequest(http.MethodGet, "/api/decisions?after="+first.NextCursor, workspaceID)).Want(http.StatusOK).JSON(&second)
	if len(second.Items) != 1 || second.NextCursor != "" {
		t.Fatalf("second page: %+v", second)
	}
	for _, item := range first.Items {
		if item.ID == second.Items[0].ID {
			t.Fatal("duplicate page item")
		}
	}
	for _, query := range []string{"after=-1", "after=x", "state=unknown"} {
		testutil.Call(t, inboxWorkspaceHandler(testHandler.ListMyDecisions),
			inboxRequest(http.MethodGet, "/api/decisions?"+query, workspaceID)).Want(http.StatusBadRequest)
	}
	issueID := dbfx.Issue(t, "Input validation")
	decision := requestTestDecision(t, issueID, "input")
	for _, answer := range []string{"   ", strings.Repeat("x", 2001)} {
		testutil.Call(t, testHandler.RespondToIssueDecision, decisionRequest(http.MethodPost, issueID, "/respond",
			map[string]string{"decision_id": decision.ID, "answer": answer})).Want(http.StatusBadRequest)
	}
}

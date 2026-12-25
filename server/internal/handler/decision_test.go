package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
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
			})).Want(http.StatusCreated)
			var history struct {
				Items []DecisionResponse `json:"items"`
			}
			testutil.Call(t, inboxWorkspaceHandler(testHandler.ListMyDecisions),
				inboxRequest(http.MethodGet, "/api/decisions?state=answered", testWorkspaceID)).Want(http.StatusOK).JSON(&history)
			found = false
			for _, item := range history.Items {
				if item.ID == decision.ID && item.Answer == answer {
					found = true
				}
			}
			if !found {
				t.Fatal("follow-up erased the previous answer")
			}
			comment, err := testHandler.Queries.GetCommentInWorkspace(t.Context(), db.GetCommentInWorkspaceParams{
				ID: parseUUID(decision.ID), WorkspaceID: parseUUID(testWorkspaceID),
			})
			if err != nil || !strings.Contains(comment.Content, "## Decision answered") {
				t.Fatalf("missing issue receipt: %v", err)
			}
			for _, method := range []string{http.MethodPut, http.MethodDelete} {
				handler := testHandler.UpdateComment
				if method == http.MethodDelete {
					handler = testHandler.DeleteComment
				}
				req := testutil.WithURLParams(newRequest(method, "/api/comments/"+decision.ID, map[string]string{"content": "changed"}),
					"commentId", decision.ID)
				testutil.Call(t, handler, req).Want(http.StatusConflict)
			}
		})
	}
}

func TestDecisionChoice(t *testing.T) {
	issueID := dbfx.Issue(t, "Pilot scope")
	request := func(kind string, options []string) *http.Request {
		return decisionRequest(http.MethodPost, issueID, "", map[string]any{
			"kind": kind, "question": "Which audience?", "options": options,
		})
	}
	for _, options := range [][]string{nil, {"One"}, {"One", " "}, {"One", " one "}, {"One", "Two\nThree"}, {"One", strings.Repeat("x", 201)}, make([]string, 11)} {
		testutil.Call(t, testHandler.CreateIssueDecision, request("choice", options)).Want(http.StatusBadRequest)
	}
	options := []string{" Internal ", "Partners", "Everyone"}
	testutil.Call(t, testHandler.CreateIssueDecision, request("input", options)).Want(http.StatusBadRequest)
	var pending DecisionResponse
	testutil.Call(t, testHandler.CreateIssueDecision, request("choice", options)).Want(http.StatusCreated).JSON(&pending)
	if strings.Join(pending.Options, "|") != "Internal|Partners|Everyone" {
		t.Fatalf("choices: %v", pending.Options)
	}
	respond := func(answer string) *http.Request {
		return decisionRequest(http.MethodPost, issueID, "/respond", map[string]string{"decision_id": pending.ID, "answer": answer})
	}
	testutil.Call(t, testHandler.RespondToIssueDecision, respond("go")).Want(http.StatusBadRequest)
	testutil.Call(t, testHandler.RespondToIssueDecision, respond("Partners")).Want(http.StatusOK)
	var current struct{ Items []DecisionResponse }
	testutil.Call(t, inboxWorkspaceHandler(testHandler.ListMyDecisions),
		inboxRequest(http.MethodGet, "/api/decisions?state=answered", testWorkspaceID)).Want(http.StatusOK).JSON(&current)
	matches := 0
	for _, item := range current.Items {
		if item.ID == pending.ID {
			matches++
		}
	}
	if matches != 1 {
		t.Fatalf("expected one history entry for the current choice, got %d", matches)
	}
	next := requestTestDecision(t, issueID, "input")
	if len(next.Options) != 0 {
		t.Fatal("options leaked to follow-up")
	}
	var history struct{ Items []DecisionResponse }
	testutil.Call(t, inboxWorkspaceHandler(testHandler.ListMyDecisions),
		inboxRequest(http.MethodGet, "/api/decisions?state=answered", testWorkspaceID)).Want(http.StatusOK).JSON(&history)
	for _, item := range history.Items {
		if item.ID == pending.ID && item.Answer == "Partners" && strings.Join(item.Options, "|") == "Internal|Partners|Everyone" {
			return
		}
	}
	t.Fatal("choice missing from issue receipt history")
}

func TestDecisionReceiptFailureRollsBackAnswer(t *testing.T) {
	issueID := dbfx.Issue(t, "Atomic decision receipt")
	decision := requestTestDecision(t, issueID, "go_nogo")
	dbfx.Insert(t, "comment", testutil.Cols{"id": decision.ID, "issue_id": issueID,
		"workspace_id": testWorkspaceID, "author_id": testUserID, "author_type": "member", "content": "Existing comment"})
	testutil.Call(t, testHandler.RespondToIssueDecision, decisionRequest(http.MethodPost, issueID, "/respond",
		map[string]string{"decision_id": decision.ID, "answer": "go"})).Want(http.StatusInternalServerError)
	issue, err := testHandler.Queries.GetIssue(t.Context(), parseUUID(issueID))
	if err != nil || parseIssueMetadata(issue.Metadata)["decision.state"] != "pending" {
		t.Fatalf("answer committed without receipt: %v", err)
	}
}

func TestDecisionFollowupPreservesLegacyAnswer(t *testing.T) {
	previousID := uuid.NewString()
	metadata, err := json.Marshal(map[string]string{
		"decision.id": previousID, "decision.owner_id": testUserID,
		"decision.question": "Which option?", "decision.kind": "input",
		"decision.state": "answered", "decision.answer": "Option B",
		"decision.requested_by": "member:" + testUserID,
	})
	if err != nil {
		t.Fatal(err)
	}
	issueID := dbfx.Issue(t, "Legacy decision", testutil.Cols{
		"metadata": testutil.Raw("'" + string(metadata) + "'::jsonb"),
	})
	requestTestDecision(t, issueID, "go_nogo")
	receipt, err := testHandler.Queries.GetCommentInWorkspace(t.Context(), db.GetCommentInWorkspaceParams{
		ID: parseUUID(previousID), WorkspaceID: parseUUID(testWorkspaceID),
	})
	if err != nil || !strings.Contains(receipt.Content, "Option B") {
		t.Fatalf("legacy answer was not archived: %v", err)
	}
	var history struct {
		Items []DecisionResponse `json:"items"`
	}
	testutil.Call(t, inboxWorkspaceHandler(testHandler.ListMyDecisions),
		inboxRequest(http.MethodGet, "/api/decisions?state=answered", testWorkspaceID)).Want(http.StatusOK).JSON(&history)
	matches := 0
	for _, item := range history.Items {
		if item.ID == previousID && item.Answer == "Option B" {
			matches++
		}
	}
	if matches != 1 {
		t.Fatalf("legacy answer appears %d times", matches)
	}
}

func TestDecisionReceiptCannotBeForgedByEditingComment(t *testing.T) {
	issueID := dbfx.Issue(t, "Receipt forgery")
	commentID := uuid.NewString()
	dbfx.Insert(t, "comment", testutil.Cols{
		"id": commentID, "issue_id": issueID, "workspace_id": testWorkspaceID,
		"author_id": testUserID, "author_type": "member", "content": "Original",
	})
	req := testutil.WithURLParams(newRequest(http.MethodPut, "/api/comments/"+commentID,
		map[string]string{"content": decisionReceiptPrefix + "{}-->"}), "commentId", commentID)
	testutil.Call(t, testHandler.UpdateComment, req).Want(http.StatusBadRequest)
}

func TestDecisionHistoryPaginationWithinOneIssue(t *testing.T) {
	ws := dbfx.Workspace(t, "History", "history-"+uuid.NewString())
	dbfx.Member(t, ws, testUserID, "owner")
	issueID := dbfx.Issue(t, "Sequential history", testutil.Cols{"workspace_id": ws})
	for i := 0; i < 51; i++ {
		id := uuid.NewString()
		content, err := decisionReceiptContent(map[string]any{
			"decision.id": id, "decision.owner_id": testUserID, "decision.question": "Next?",
			"decision.kind": "input", "decision.state": "answered", "decision.answer": "Proceed",
		}, "")
		if err != nil {
			t.Fatal(err)
		}
		dbfx.Insert(t, "comment", testutil.Cols{"id": id, "issue_id": issueID, "workspace_id": ws,
			"author_id": testUserID, "author_type": "member", "type": "system", "quick_action_id": id, "content": content})
	}
	var first, second struct {
		Items []DecisionResponse `json:"items"`
		Next  string             `json:"next_cursor"`
	}
	testutil.Call(t, inboxWorkspaceHandler(testHandler.ListMyDecisions),
		inboxRequest(http.MethodGet, "/api/decisions?state=answered", ws)).Want(http.StatusOK).JSON(&first)
	testutil.Call(t, inboxWorkspaceHandler(testHandler.ListMyDecisions),
		inboxRequest(http.MethodGet, "/api/decisions?state=answered&after="+first.Next, ws)).Want(http.StatusOK).JSON(&second)
	if len(first.Items) != 50 || len(second.Items) != 1 || second.Next != "" {
		t.Fatalf("history pages %d, %d", len(first.Items), len(second.Items))
	}
	for _, item := range first.Items {
		if item.ID == second.Items[0].ID {
			t.Fatal("history duplicated across pages")
		}
	}
}

func TestDecisionReceiptCannotDispatchUserText(t *testing.T) {
	agent := uuid.NewString()
	content, err := decisionReceiptContent(map[string]any{
		"decision.question": "[Other](mention://agent/" + uuid.NewString() + ")",
		"decision.answer":   "[Other](mention://agent/" + uuid.NewString() + ")",
		"decision.kind":     "input", "private": "must not be copied",
	}, "agent:"+agent)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(content, "mention://") != 1 || !strings.Contains(content, "mention://agent/"+agent) || strings.Contains(content, "must not be copied") {
		t.Fatalf("unsafe receipt: %s", content)
	}
}

func TestDecisionConcurrentFollowupsAllowOneRequest(t *testing.T) {
	issueID := dbfx.Issue(t, "Concurrent follow-up")
	first := requestTestDecision(t, issueID, "go_nogo")
	testutil.Call(t, testHandler.RespondToIssueDecision, decisionRequest(http.MethodPost, issueID, "/respond",
		map[string]string{"decision_id": first.ID, "answer": "go"})).Want(http.StatusOK)
	var wg sync.WaitGroup
	codes := make(chan int, 2)
	for i := 0; i < 2; i++ {
		wg.Go(func() {
			codes <- testutil.Call(t, testHandler.CreateIssueDecision, decisionRequest(http.MethodPost, issueID, "",
				map[string]string{"question": "Follow up?", "kind": "input"})).Code
		})
	}
	wg.Wait()
	close(codes)
	var success, conflict int
	for code := range codes {
		if code == http.StatusCreated {
			success++
		} else if code == http.StatusConflict {
			conflict++
		} else {
			t.Fatalf("unexpected %d", code)
		}
	}
	if success != 1 || conflict != 1 {
		t.Fatalf("success %d conflict %d", success, conflict)
	}
}

func TestDecisionAnswerDispatchesOnlyRequestingAgent(t *testing.T) {
	requester := createHandlerTestAgent(t, "Decision requester", nil)
	unrelated := createHandlerTestAgent(t, "Unrelated assignee", nil)
	issueID := createCommentTriggerPreviewIssue(t, "Decision continuation", "agent", unrelated)
	req := decisionRequest(http.MethodPost, issueID, "", map[string]string{
		"question": "Proceed?", "kind": "go_nogo", "owner_id": testUserID,
		"context": "Staging only", "recommendation": "Go", "consequences": "No production access",
	})
	req.Header.Set("X-Actor-Source", "task_token")
	req.Header.Set("X-Agent-ID", requester)
	var decision DecisionResponse
	testutil.Call(t, testHandler.CreateIssueDecision, req).Want(http.StatusCreated).JSON(&decision)
	if decision.RequestedBy != "agent:"+requester || decision.Context != "Staging only" {
		t.Fatalf("request provenance: %+v", decision)
	}
	var answer DecisionResponse
	testutil.Call(t, testHandler.RespondToIssueDecision, decisionRequest(http.MethodPost, issueID, "/respond",
		map[string]string{"decision_id": decision.ID, "answer": "go"})).Want(http.StatusOK).JSON(&answer)
	if len(answer.TriggerOutcomes) != 1 || answer.TriggerOutcomes[0].TargetID != requester {
		t.Fatalf("continuation: %+v", answer.TriggerOutcomes)
	}
	if got := countQueuedCommentTriggerTasks(t, issueID, requester); got != 1 {
		t.Fatalf("requester tasks %d", got)
	}
	if got := countQueuedCommentTriggerTasks(t, issueID, unrelated); got != 0 {
		t.Fatalf("unrelated tasks %d", got)
	}
	testutil.Call(t, testHandler.RespondToIssueDecision, decisionRequest(http.MethodPost, issueID, "/respond",
		map[string]string{"decision_id": decision.ID, "answer": "go"})).Want(http.StatusConflict)
	if got := countQueuedCommentTriggerTasks(t, issueID, requester); got != 1 {
		t.Fatalf("replayed continuation %d", got)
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

func TestDecisionChoiceWriteIn(t *testing.T) {
	issueID := dbfx.Issue(t, "Write-in choice")
	var pending DecisionResponse
	testutil.Call(t, testHandler.CreateIssueDecision, decisionRequest(http.MethodPost, issueID, "", map[string]any{
		"question": "Which audience?", "kind": "choice", "options": []string{"Internal", "Partners"},
	})).Want(http.StatusCreated).JSON(&pending)
	respond := func(id, answer string) *http.Request {
		return decisionRequest(http.MethodPost, issueID, "/respond", map[string]any{
			"decision_id": id, "answer": answer, "write_in": true, "note": "This week",
		})
	}
	for _, invalid := range []string{" \n ", strings.Repeat("x", 2001)} {
		testutil.Call(t, testHandler.RespondToIssueDecision, respond(pending.ID, invalid)).Want(http.StatusBadRequest)
	}
	testutil.Call(t, testHandler.RespondToIssueDecision, respond(pending.ID, "  Pilot group  ")).Want(http.StatusOK)
	next := requestTestDecision(t, issueID, "go_nogo")
	testutil.Call(t, testHandler.RespondToIssueDecision, respond(next.ID, "go")).Want(http.StatusBadRequest)
	var history struct{ Items []DecisionResponse }
	testutil.Call(t, inboxWorkspaceHandler(testHandler.ListMyDecisions),
		inboxRequest(http.MethodGet, "/api/decisions?state=answered", testWorkspaceID)).Want(http.StatusOK).JSON(&history)
	for _, item := range history.Items {
		if item.ID == pending.ID && item.Answer == "Pilot group" && item.Note == "This week" && strings.Join(item.Options, "|") == "Internal|Partners" {
			return
		}
	}
	t.Fatal("write-in answer, note and original options missing from history")
}

func TestDecisionPendingQueueReflectsIssueResolution(t *testing.T) {
	createTestCustomStatus(t, "accepted", "done")
	createTestCustomStatus(t, "withdrawn", "closed")
	issueID := dbfx.Issue(t, "Resolve in discussion")
	var decision DecisionResponse
	testutil.Call(t, testHandler.CreateIssueDecision, decisionRequest(http.MethodPost, issueID, "", map[string]any{
		"question": "Which audience?", "kind": "choice", "options": []string{"Internal", "Partners"},
	})).Want(http.StatusCreated).JSON(&decision)
	checkPending := func(want bool) {
		t.Helper()
		var page struct{ Items []DecisionResponse }
		testutil.Call(t, inboxWorkspaceHandler(testHandler.ListMyDecisions),
			inboxRequest(http.MethodGet, "/api/decisions", testWorkspaceID)).Want(http.StatusOK).JSON(&page)
		for _, item := range page.Items {
			if item.ID == decision.ID {
				if !want {
					t.Fatal("resolved request still pending")
				}
				return
			}
		}
		if want {
			t.Fatal("open request missing")
		}
	}
	dbfx.Comment(t, issueID, "Partners", testutil.Cols{"created_at": testutil.Raw("now() - interval '1 day'")})
	dbfx.Comment(t, issueID, "Partners", testutil.Cols{"author_id": uuid.NewString()})
	dbfx.Comment(t, issueID, "Partners?")
	checkPending(true)
	for _, status := range []string{"done", "cancelled", "accepted", "withdrawn"} {
		dbfx.Exec(t, `UPDATE issue SET status = $2 WHERE id = $1`, issueID, status)
		checkPending(false)
	}
	dbfx.Exec(t, `UPDATE issue SET status = 'blocked' WHERE id = $1`, issueID)
	checkPending(true)
	dbfx.Comment(t, issueID, "Partners\n")
	checkPending(false)
	testutil.Call(t, testHandler.CreateIssueDecision, decisionRequest(http.MethodPost, issueID, "", map[string]string{
		"question": "Next?", "kind": "input",
	})).Want(http.StatusConflict)
	testutil.Call(t, testHandler.RespondToIssueDecision, decisionRequest(http.MethodPost, issueID, "/respond", map[string]string{
		"decision_id": decision.ID, "answer": "Partners",
	})).Want(http.StatusOK)
	decision = requestTestDecision(t, issueID, "input")
	checkPending(true)

	issueID = dbfx.Issue(t, "Go or no-go")
	decision = requestTestDecision(t, issueID, "go_nogo")
	dbfx.Comment(t, issueID, "Go ahead?")
	checkPending(true)
	dbfx.Comment(t, issueID, "No-go")
	checkPending(false)

	issueID = dbfx.Issue(t, "Open input")
	decision = requestTestDecision(t, issueID, "input")
	dbfx.Comment(t, issueID, "Go")
	checkPending(true)
}

func TestDecisionCreationRequiresOpenIssue(t *testing.T) {
	createTestCustomStatus(t, "accepted", "done")
	createTestCustomStatus(t, "withdrawn", "closed")
	for _, status := range []string{"done", "cancelled", "accepted", "withdrawn"} {
		t.Run(status, func(t *testing.T) {
			issueID := dbfx.Issue(t, "Closed issue", testutil.Cols{"status": status})
			resp := testutil.Call(t, testHandler.CreateIssueDecision, decisionRequest(http.MethodPost, issueID, "", map[string]string{
				"question": "Proceed?", "kind": "input",
			})).Want(http.StatusConflict)
			if !strings.Contains(resp.Text(), "reopen") {
				t.Fatalf("missing reopen instruction: %s", resp.Text())
			}
			dbfx.Exec(t, `UPDATE issue SET status = 'todo' WHERE id = $1`, issueID)
			requestTestDecision(t, issueID, "input")
		})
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

func TestDecisionDismissRecordsHistoryWithoutAgentDispatch(t *testing.T) {
	agentID := createHandlerTestAgent(t, "Dismiss Requester", nil)
	issueID := dbfx.Issue(t, "Stale decision to dismiss")
	agentReq := decisionRequest(http.MethodPost, issueID, "", map[string]string{
		"owner_id": testUserID, "question": "Still needed?", "kind": "go_nogo",
	})
	agentReq.Header.Set("X-Actor-Source", "task_token")
	agentReq.Header.Set("X-Agent-ID", agentID)
	var created DecisionResponse
	testutil.Call(t, testHandler.CreateIssueDecision, agentReq).Want(http.StatusCreated).JSON(&created)

	// Agents and non-owners cannot dismiss.
	agentDismiss := decisionRequest(http.MethodPost, issueID, "/dismiss", map[string]string{"decision_id": created.ID})
	agentDismiss.Header.Set("X-Actor-Source", "task_token")
	agentDismiss.Header.Set("X-Agent-ID", agentID)
	testutil.Call(t, testHandler.DismissIssueDecision, agentDismiss).Want(http.StatusForbidden)
	other := dbfx.User(t, "Other Member", "other-"+uuid.NewString()+"@multica.ai")
	dbfx.Member(t, testWorkspaceID, other, "member")
	otherDismiss := decisionRequest(http.MethodPost, issueID, "/dismiss", map[string]string{"decision_id": created.ID})
	otherDismiss.Header.Set("X-User-ID", other)
	testutil.Call(t, testHandler.DismissIssueDecision, otherDismiss).Want(http.StatusForbidden)

	// Owner dismisses cleanly without waking the requesting agent.
	var dismissed DecisionResponse
	testutil.Call(t, testHandler.DismissIssueDecision, decisionRequest(http.MethodPost, issueID, "/dismiss", map[string]string{
		"decision_id": created.ID, "reason": "Already resolved in thread",
	})).Want(http.StatusOK).JSON(&dismissed)
	if dismissed.State != "dismissed" || dismissed.Answer != "" || dismissed.Note != "Already resolved in thread" {
		t.Fatalf("unexpected dismissed response: %+v", dismissed)
	}
	if len(dismissed.TriggerOutcomes) != 0 {
		t.Fatalf("dismiss must not dispatch agent runs: %+v", dismissed.TriggerOutcomes)
	}
	var taskCount int
	if err := testPool.QueryRow(t.Context(), `SELECT count(*) FROM agent_task_queue WHERE issue_id = $1`, issueID).Scan(&taskCount); err != nil {
		t.Fatal(err)
	}
	if taskCount != 0 {
		t.Fatalf("expected 0 enqueued tasks after dismiss, got %d", taskCount)
	}
	var receipt string
	if err := testPool.QueryRow(t.Context(), `SELECT content FROM comment WHERE id = $1`, created.ID).Scan(&receipt); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(receipt, "mention://agent/") || !strings.Contains(receipt, "Decision dismissed") {
		t.Fatalf("unexpected dismiss receipt: %s", receipt)
	}

	// Absent from pending, present in history and dismissed.
	var pending, history struct{ Items []DecisionResponse }
	testutil.Call(t, inboxWorkspaceHandler(testHandler.ListMyDecisions),
		inboxRequest(http.MethodGet, "/api/decisions?state=pending", testWorkspaceID)).Want(http.StatusOK).JSON(&pending)
	for _, item := range pending.Items {
		if item.ID == created.ID {
			t.Fatal("dismissed decision still listed in pending")
		}
	}
	testutil.Call(t, inboxWorkspaceHandler(testHandler.ListMyDecisions),
		inboxRequest(http.MethodGet, "/api/decisions?state=history", testWorkspaceID)).Want(http.StatusOK).JSON(&history)
	found := false
	for _, item := range history.Items {
		if item.ID == created.ID && item.State == "dismissed" && item.Note == "Already resolved in thread" {
			found = true
			break
		}
	}
	if !found {
		t.Fatal("dismissed decision missing from history")
	}
	// Follow-up decision can be requested after dismissal.
	next := requestTestDecision(t, issueID, "input")
	if next.ID == created.ID || next.State != "pending" {
		t.Fatalf("unexpected follow-up after dismiss: %+v", next)
	}
}

func TestDecisionWithdrawByAgentAndSourceCommentValidation(t *testing.T) {
	agentID := createHandlerTestAgent(t, "Withdraw Agent", nil)
	issueID := dbfx.Issue(t, "Out-of-band resolved decision")
	otherIssueID := dbfx.Issue(t, "Other issue")
	otherCommentID := dbfx.Comment(t, otherIssueID, "Unrelated reply")
	sourceCommentID := dbfx.Comment(t, issueID, "Go ahead with option B in the thread")

	req := decisionRequest(http.MethodPost, issueID, "", map[string]string{
		"owner_id": testUserID, "question": "Proceed?", "kind": "go_nogo",
	})
	req.Header.Set("X-Actor-Source", "task_token")
	req.Header.Set("X-Agent-ID", agentID)
	var created DecisionResponse
	testutil.Call(t, testHandler.CreateIssueDecision, req).Want(http.StatusCreated).JSON(&created)

	// Missing reason or cross-issue source_comment_id rejected.
	bad := decisionRequest(http.MethodPost, issueID, "/withdraw", map[string]string{"reason": "  "})
	bad.Header.Set("X-Actor-Source", "task_token")
	bad.Header.Set("X-Agent-ID", agentID)
	testutil.Call(t, testHandler.WithdrawIssueDecision, bad).Want(http.StatusBadRequest)
	crossIssue := decisionRequest(http.MethodPost, issueID, "/withdraw", map[string]string{
		"reason": "Resolved", "source_comment_id": otherCommentID,
	})
	crossIssue.Header.Set("X-Actor-Source", "task_token")
	crossIssue.Header.Set("X-Agent-ID", agentID)
	testutil.Call(t, testHandler.WithdrawIssueDecision, crossIssue).Want(http.StatusBadRequest)

	// Valid agent withdrawal transitions to withdrawn without dispatching.
	withdrawReq := decisionRequest(http.MethodPost, issueID, "/withdraw", map[string]string{
		"decision_id": created.ID, "reason": "Owner replied out-of-band", "source_comment_id": sourceCommentID,
	})
	withdrawReq.Header.Set("X-Actor-Source", "task_token")
	withdrawReq.Header.Set("X-Agent-ID", agentID)
	var withdrawn DecisionResponse
	testutil.Call(t, testHandler.WithdrawIssueDecision, withdrawReq).Want(http.StatusOK).JSON(&withdrawn)
	if withdrawn.State != "withdrawn" || withdrawn.Answer != "" || withdrawn.SourceCommentID != sourceCommentID || withdrawn.ClosedBy != "agent:"+agentID {
		t.Fatalf("unexpected withdrawn response: %+v", withdrawn)
	}
	var taskCount int
	if err := testPool.QueryRow(t.Context(), `SELECT count(*) FROM agent_task_queue WHERE issue_id = $1`, issueID).Scan(&taskCount); err != nil {
		t.Fatal(err)
	}
	if taskCount != 0 {
		t.Fatalf("expected 0 enqueued tasks after withdraw, got %d", taskCount)
	}
	var history struct{ Items []DecisionResponse }
	testutil.Call(t, inboxWorkspaceHandler(testHandler.ListMyDecisions),
		inboxRequest(http.MethodGet, "/api/decisions?state=withdrawn", testWorkspaceID)).Want(http.StatusOK).JSON(&history)
	found := false
	for _, item := range history.Items {
		if item.ID == created.ID && item.State == "withdrawn" && item.SourceCommentID == sourceCommentID {
			found = true
			break
		}
	}
	if !found {
		t.Fatal("withdrawn decision missing from withdrawn history")
	}
}

func TestDecisionStaleIndicatorWithoutAutoAnsweringGoNoGo(t *testing.T) {
	issueID := dbfx.Issue(t, "Blocked decision", testutil.Cols{"status": "blocked"})
	decision := requestTestDecision(t, issueID, "go_nogo")

	// Owner posts a nuanced discussion comment (not an exact go/no-go answer): stays pending, marked stale with preview.
	dbfx.Comment(t, issueID, "Let's discuss staging scope first before deciding.")
	var page struct{ Items []DecisionResponse }
	testutil.Call(t, inboxWorkspaceHandler(testHandler.ListMyDecisions),
		inboxRequest(http.MethodGet, "/api/decisions?state=pending", testWorkspaceID)).Want(http.StatusOK).JSON(&page)
	var found *DecisionResponse
	for i := range page.Items {
		if page.Items[i].ID == decision.ID {
			found = &page.Items[i]
			break
		}
	}
	if found == nil {
		t.Fatal("go_nogo decision should stay pending on non-explicit comment")
	}
	if !found.Stale || found.StaleReason != "owner_commented" || !strings.Contains(found.StalePreview, "staging scope") {
		t.Fatalf("expected stale owner_commented with preview, got %+v", found)
	}

	// Moving issue out of blocked also marks issue_progressed.
	dbfx.Exec(t, `UPDATE issue SET status = 'in_progress' WHERE id = $1`, issueID)
	testutil.Call(t, inboxWorkspaceHandler(testHandler.ListMyDecisions),
		inboxRequest(http.MethodGet, "/api/decisions?state=pending", testWorkspaceID)).Want(http.StatusOK).JSON(&page)
	found = nil
	for i := range page.Items {
		if page.Items[i].ID == decision.ID {
			found = &page.Items[i]
			break
		}
	}
	if found == nil || !found.Stale || found.StaleReason != "owner_commented_and_issue_progressed" {
		t.Fatalf("expected owner_commented_and_issue_progressed, got %+v", found)
	}
}

func TestDecisionAutoClosesWhenIssueMovesToTerminalStatus(t *testing.T) {
	createTestCustomStatus(t, "archived_done", "closed")
	for _, targetStatus := range []string{"done", "cancelled", "archived_done"} {
		t.Run(targetStatus, func(t *testing.T) {
			issueID := dbfx.Issue(t, "Auto close "+targetStatus, testutil.Cols{"status": "blocked"})
			decision := requestTestDecision(t, issueID, "go_nogo")
			updateReq := testutil.WithURLParams(newRequest(http.MethodPut, "/api/issues/"+issueID, map[string]string{"status": targetStatus}), "id", issueID)
			testutil.Call(t, testHandler.UpdateIssue, updateReq).Want(http.StatusOK)

			var pending, history struct{ Items []DecisionResponse }
			testutil.Call(t, inboxWorkspaceHandler(testHandler.ListMyDecisions),
				inboxRequest(http.MethodGet, "/api/decisions?state=pending", testWorkspaceID)).Want(http.StatusOK).JSON(&pending)
			for _, item := range pending.Items {
				if item.ID == decision.ID {
					t.Fatal("auto-closed decision still pending")
				}
			}
			testutil.Call(t, inboxWorkspaceHandler(testHandler.ListMyDecisions),
				inboxRequest(http.MethodGet, "/api/decisions?state=history", testWorkspaceID)).Want(http.StatusOK).JSON(&history)
			found := false
			for _, item := range history.Items {
				if item.ID == decision.ID && item.State == "withdrawn" && item.Answer == "" {
					found = true
					break
				}
			}
			if !found {
				t.Fatalf("auto-closed decision missing from history for status %s", targetStatus)
			}
		})
	}
}

func TestDecisionHelpDecideConsensusAutoResolvesAndResumesRequester(t *testing.T) {
	requester := createHandlerTestAgent(t, "Consensus Requester", nil)
	reviewer := createHandlerTestAgent(t, "Consensus Reviewer", nil)
	issueID := createCommentTriggerPreviewIssue(t, "Help me decide consensus", "agent", requester)

	createReq := decisionRequest(http.MethodPost, issueID, "", map[string]any{
		"owner_id":           testUserID,
		"question":           "Which rollout option should we take?",
		"kind":               "choice",
		"options":            []string{"Internal", "Partners"},
		"recommendation":     "Partners — broader signal with bounded risk.",
		"recommended_choice": "Partners",
	})
	createReq.Header.Set("X-Actor-Source", "task_token")
	createReq.Header.Set("X-Agent-ID", requester)
	var created DecisionResponse
	testutil.Call(t, testHandler.CreateIssueDecision, createReq).Want(http.StatusCreated).JSON(&created)
	if created.RecommendedChoice != "Partners" {
		t.Fatalf("expected recommended_choice Partners, got %+v", created)
	}

	// Owner asks reviewer agent to help decide.
	var helpResp DecisionResponse
	testutil.Call(t, testHandler.RequestDecisionHelp, decisionRequest(http.MethodPost, issueID, "/help-decide", map[string]string{
		"decision_id":       created.ID,
		"reviewer_agent_id": reviewer,
		"note":              "Verify rollout blast radius",
	})).Want(http.StatusOK).JSON(&helpResp)
	if helpResp.ReviewState != "pending" || helpResp.ReviewerAgentID != reviewer || helpResp.ReviewID == "" {
		t.Fatalf("unexpected help response: %+v", helpResp)
	}
	if got := countQueuedCommentTriggerTasks(t, issueID, reviewer); got != 1 {
		t.Fatalf("expected reviewer agent task queued, got %d", got)
	}

	// Reviewer agent independently agrees on "Partners".
	reviewReq := decisionRequest(http.MethodPost, issueID, "/review", map[string]string{
		"decision_id": created.ID,
		"review_id":   helpResp.ReviewID,
		"choice":      "Partners",
		"reasoning":   "Telemetry confirms Partners cohort is safe.",
	})
	reviewReq.Header.Set("X-Actor-Source", "task_token")
	reviewReq.Header.Set("X-Agent-ID", reviewer)
	var agreed DecisionResponse
	testutil.Call(t, testHandler.SubmitDecisionReview, reviewReq).Want(http.StatusOK).JSON(&agreed)
	if agreed.State != "answered" || agreed.Answer != "Partners" || agreed.ReviewState != "agreed" || agreed.ClosedBy != "consensus:"+reviewer {
		t.Fatalf("unexpected consensus response: %+v", agreed)
	}
	if got := countQueuedCommentTriggerTasks(t, issueID, requester); got != 1 {
		t.Fatalf("expected requesting agent resumed once on consensus, got %d", got)
	}
	var receipt string
	if err := testPool.QueryRow(t.Context(), `SELECT content FROM comment WHERE id = $1`, created.ID).Scan(&receipt); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(receipt, "delegated agent consensus") || !strings.Contains(receipt, "mention://agent/"+requester) {
		t.Fatalf("unexpected consensus receipt: %s", receipt)
	}
}

func TestDecisionHelpDecideDisagreementReturnsToOwner(t *testing.T) {
	requester := createHandlerTestAgent(t, "Disagree Requester", nil)
	reviewer := createHandlerTestAgent(t, "Disagree Reviewer", nil)
	issueID := createCommentTriggerPreviewIssue(t, "Help me decide disagreement", "agent", requester)

	createReq := decisionRequest(http.MethodPost, issueID, "", map[string]any{
		"owner_id":           testUserID,
		"question":           "Which audience?",
		"kind":               "choice",
		"options":            []string{"Internal", "Partners"},
		"recommended_choice": "Partners",
	})
	createReq.Header.Set("X-Actor-Source", "task_token")
	createReq.Header.Set("X-Agent-ID", requester)
	var created DecisionResponse
	testutil.Call(t, testHandler.CreateIssueDecision, createReq).Want(http.StatusCreated).JSON(&created)

	var helpResp DecisionResponse
	testutil.Call(t, testHandler.RequestDecisionHelp, decisionRequest(http.MethodPost, issueID, "/help-decide", map[string]string{
		"decision_id":       created.ID,
		"reviewer_agent_id": reviewer,
	})).Want(http.StatusOK).JSON(&helpResp)

	// Reviewer agent disagrees ("Internal") -> stays pending for owner tradeoff, does NOT resume requester.
	reviewReq := decisionRequest(http.MethodPost, issueID, "/review", map[string]string{
		"decision_id": created.ID,
		"review_id":   helpResp.ReviewID,
		"choice":      "Internal",
		"reasoning":   "Migration rollback is untested.",
	})
	reviewReq.Header.Set("X-Actor-Source", "task_token")
	reviewReq.Header.Set("X-Agent-ID", reviewer)
	var disagreed DecisionResponse
	testutil.Call(t, testHandler.SubmitDecisionReview, reviewReq).Want(http.StatusOK).JSON(&disagreed)
	if disagreed.State != "pending" || disagreed.ReviewState != "disagreed" || disagreed.ReviewerChoice != "Internal" || disagreed.ReviewerNote != "Migration rollback is untested." {
		t.Fatalf("unexpected disagreement response: %+v", disagreed)
	}
	if got := countQueuedCommentTriggerTasks(t, issueID, requester); got != 0 {
		t.Fatalf("disagreement must not resume requesting agent, got %d tasks", got)
	}
	// Disagreement comment must surface canonical recommended_choice even when recommendation prose is empty.
	var disagreementComment string
	if err := testPool.QueryRow(t.Context(),
		`SELECT content FROM comment WHERE issue_id = $1 AND type = 'system' ORDER BY created_at DESC LIMIT 1`,
		issueID,
	).Scan(&disagreementComment); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(disagreementComment, "Requesting agent's recommendation") || !strings.Contains(disagreementComment, "> Partners") {
		t.Fatalf("disagreement comment missing canonical recommended_choice: %s", disagreementComment)
	}

	// Owner can still make the final decision afterwards.
	var final DecisionResponse
	testutil.Call(t, testHandler.RespondToIssueDecision, decisionRequest(http.MethodPost, issueID, "/respond", map[string]string{
		"decision_id": created.ID,
		"answer":      "Internal",
		"note":        "Siding with reviewer until rollback is verified.",
	})).Want(http.StatusOK).JSON(&final)
	if final.State != "answered" || final.Answer != "Internal" {
		t.Fatalf("expected owner to resolve after disagreement, got %+v", final)
	}
}

func TestDecisionHelpDecideFalseAgreementStaysAdvisory(t *testing.T) {
	requester := createHandlerTestAgent(t, "Advisory Requester", nil)
	reviewer := createHandlerTestAgent(t, "Advisory Reviewer", nil)

	// Case 1: Ambiguous prose ("Go is unsafe; choose no-go") must never auto-resolve when reviewer picks "go".
	issue1 := createCommentTriggerPreviewIssue(t, "Ambiguous prose advisory", "agent", requester)
	createProse := decisionRequest(http.MethodPost, issue1, "", map[string]string{
		"owner_id":       testUserID,
		"question":       "Ship now?",
		"kind":           "go_nogo",
		"recommendation": "Go is unsafe; choose no-go",
	})
	createProse.Header.Set("X-Actor-Source", "task_token")
	createProse.Header.Set("X-Agent-ID", requester)
	var d1 DecisionResponse
	testutil.Call(t, testHandler.CreateIssueDecision, createProse).Want(http.StatusCreated).JSON(&d1)

	var h1 DecisionResponse
	testutil.Call(t, testHandler.RequestDecisionHelp, decisionRequest(http.MethodPost, issue1, "/help-decide", map[string]string{
		"decision_id": d1.ID, "reviewer_agent_id": reviewer,
	})).Want(http.StatusOK).JSON(&h1)

	r1 := decisionRequest(http.MethodPost, issue1, "/review", map[string]string{
		"decision_id": d1.ID, "review_id": h1.ReviewID, "choice": "go", "reasoning": "Looks ready.",
	})
	r1.Header.Set("X-Actor-Source", "task_token")
	r1.Header.Set("X-Agent-ID", reviewer)
	var out1 DecisionResponse
	testutil.Call(t, testHandler.SubmitDecisionReview, r1).Want(http.StatusOK).JSON(&out1)
	if out1.State != "pending" || out1.ReviewState != "reviewed" || out1.Answer != "" {
		t.Fatalf("ambiguous prose must stay pending/reviewed, got %+v", out1)
	}
	if got := countQueuedCommentTriggerTasks(t, issue1, requester); got != 0 {
		t.Fatalf("ambiguous prose must not resume requester, got %d tasks", got)
	}

	// Case 2: Member-created decision with explicit recommended_choice must stay advisory (no second agent).
	issue2 := dbfx.Issue(t, "Member request advisory")
	var d2 DecisionResponse
	testutil.Call(t, testHandler.CreateIssueDecision, decisionRequest(http.MethodPost, issue2, "", map[string]any{
		"owner_id":           testUserID,
		"question":           "Which audience?",
		"kind":               "choice",
		"options":            []string{"Internal", "Partners"},
		"recommended_choice": "Partners",
	})).Want(http.StatusCreated).JSON(&d2)

	var h2 DecisionResponse
	testutil.Call(t, testHandler.RequestDecisionHelp, decisionRequest(http.MethodPost, issue2, "/help-decide", map[string]string{
		"decision_id": d2.ID, "reviewer_agent_id": reviewer,
	})).Want(http.StatusOK).JSON(&h2)

	r2 := decisionRequest(http.MethodPost, issue2, "/review", map[string]string{
		"decision_id": d2.ID, "review_id": h2.ReviewID, "choice": "Partners", "reasoning": "Agree with Partners.",
	})
	r2.Header.Set("X-Actor-Source", "task_token")
	r2.Header.Set("X-Agent-ID", reviewer)
	var out2 DecisionResponse
	testutil.Call(t, testHandler.SubmitDecisionReview, r2).Want(http.StatusOK).JSON(&out2)
	if out2.State != "pending" || out2.ReviewState != "reviewed" || out2.Answer != "" {
		t.Fatalf("member-originated decision must stay pending/reviewed, got %+v", out2)
	}
}

func TestDecisionHelpDecideConcurrentAndStaleVerdicts(t *testing.T) {
	requester := createHandlerTestAgent(t, "Race Requester", nil)
	reviewerA := createHandlerTestAgent(t, "Race Reviewer A", nil)
	reviewerB := createHandlerTestAgent(t, "Race Reviewer B", nil)
	issueID := createCommentTriggerPreviewIssue(t, "Concurrent help-decide", "agent", requester)

	createReq := decisionRequest(http.MethodPost, issueID, "", map[string]any{
		"owner_id":           testUserID,
		"question":           "Proceed?",
		"kind":               "go_nogo",
		"recommended_choice": "go",
	})
	createReq.Header.Set("X-Actor-Source", "task_token")
	createReq.Header.Set("X-Agent-ID", requester)
	var created DecisionResponse
	testutil.Call(t, testHandler.CreateIssueDecision, createReq).Want(http.StatusCreated).JSON(&created)

	// Competing help-decide requests: only one may succeed atomically.
	type helpRes struct {
		status int
		resp   DecisionResponse
	}
	ch := make(chan helpRes, 2)
	for _, agentID := range []string{reviewerA, reviewerB} {
		go func(rev string) {
			rec := testutil.Call(t, testHandler.RequestDecisionHelp, decisionRequest(http.MethodPost, issueID, "/help-decide", map[string]string{
				"decision_id": created.ID, "reviewer_agent_id": rev,
			}))
			var out DecisionResponse
			if rec.Code == http.StatusOK {
				rec.JSON(&out)
			}
			ch <- helpRes{status: rec.Code, resp: out}
		}(agentID)
	}
	res1, res2 := <-ch, <-ch
	var winner DecisionResponse
	okCount, conflictCount := 0, 0
	for _, res := range []helpRes{res1, res2} {
		if res.status == http.StatusOK {
			okCount++
			winner = res.resp
		} else if res.status == http.StatusConflict {
			conflictCount++
		}
	}
	if okCount != 1 || conflictCount != 1 {
		t.Fatalf("expected 1 OK and 1 Conflict from competing help-decide, got %d OK and %d Conflict", okCount, conflictCount)
	}

	// Omitted decision_id or review_id must be rejected with 400.
	missingIDs := decisionRequest(http.MethodPost, issueID, "/review", map[string]string{
		"choice": "no_go", "reasoning": "Missing IDs",
	})
	missingIDs.Header.Set("X-Actor-Source", "task_token")
	missingIDs.Header.Set("X-Agent-ID", winner.ReviewerAgentID)
	testutil.Call(t, testHandler.SubmitDecisionReview, missingIDs).Want(http.StatusBadRequest)

	// Winner submits disagreement verdict.
	v1 := decisionRequest(http.MethodPost, issueID, "/review", map[string]string{
		"decision_id": created.ID, "review_id": winner.ReviewID, "choice": "no_go", "reasoning": "Needs soak test.",
	})
	v1.Header.Set("X-Actor-Source", "task_token")
	v1.Header.Set("X-Agent-ID", winner.ReviewerAgentID)
	testutil.Call(t, testHandler.SubmitDecisionReview, v1).Want(http.StatusOK)

	// Delayed retry with same review_id must conflict and not overwrite disagreement.
	retry := decisionRequest(http.MethodPost, issueID, "/review", map[string]string{
		"decision_id": created.ID, "review_id": winner.ReviewID, "choice": "go", "reasoning": "Delayed retry.",
	})
	retry.Header.Set("X-Actor-Source", "task_token")
	retry.Header.Set("X-Agent-ID", winner.ReviewerAgentID)
	testutil.Call(t, testHandler.SubmitDecisionReview, retry).Want(http.StatusConflict)

	// Owner starts a second review attempt; stale review_id from attempt 1 must still conflict.
	otherReviewer := reviewerB
	if winner.ReviewerAgentID == reviewerB {
		otherReviewer = reviewerA
	}
	var secondAttempt DecisionResponse
	testutil.Call(t, testHandler.RequestDecisionHelp, decisionRequest(http.MethodPost, issueID, "/help-decide", map[string]string{
		"decision_id": created.ID, "reviewer_agent_id": otherReviewer,
	})).Want(http.StatusOK).JSON(&secondAttempt)
	if secondAttempt.ReviewID == "" || secondAttempt.ReviewID == winner.ReviewID {
		t.Fatalf("expected distinct review_id for second attempt, got %q vs %q", secondAttempt.ReviewID, winner.ReviewID)
	}
	staleAttempt := decisionRequest(http.MethodPost, issueID, "/review", map[string]string{
		"decision_id": created.ID, "review_id": winner.ReviewID, "choice": "go", "reasoning": "Stale attempt.",
	})
	staleAttempt.Header.Set("X-Actor-Source", "task_token")
	staleAttempt.Header.Set("X-Agent-ID", otherReviewer)
	testutil.Call(t, testHandler.SubmitDecisionReview, staleAttempt).Want(http.StatusConflict)
}

func TestDecisionHelpDecideBlockedDispatchAllowsReselection(t *testing.T) {
	requester := createHandlerTestAgent(t, "Dispatch Requester", nil)
	unboundReviewer := dbfx.Agent(t, "Unbound Reviewer", "")
	boundReviewer := createHandlerTestAgent(t, "Bound Reviewer", nil)
	issueID := createCommentTriggerPreviewIssue(t, "Blocked reviewer dispatch", "agent", requester)

	createReq := decisionRequest(http.MethodPost, issueID, "", map[string]string{
		"owner_id": testUserID,
		"question": "Proceed?",
		"kind":     "go_nogo",
	})
	createReq.Header.Set("X-Actor-Source", "task_token")
	createReq.Header.Set("X-Agent-ID", requester)
	var created DecisionResponse
	testutil.Call(t, testHandler.CreateIssueDecision, createReq).Want(http.StatusCreated).JSON(&created)

	// Selecting an unbound reviewer must report blocked outcome and mark review_state=failed so owner can reselect.
	var blockedResp DecisionResponse
	testutil.Call(t, testHandler.RequestDecisionHelp, decisionRequest(http.MethodPost, issueID, "/help-decide", map[string]string{
		"decision_id": created.ID, "reviewer_agent_id": unboundReviewer,
	})).Want(http.StatusOK).JSON(&blockedResp)
	if blockedResp.ReviewState != "failed" {
		t.Fatalf("expected review_state=failed on blocked dispatch, got %+v", blockedResp)
	}
	if len(blockedResp.TriggerOutcomes) == 0 || blockedResp.TriggerOutcomes[0].Status != DispatchBlocked {
		t.Fatalf("expected blocked trigger outcome, got %+v", blockedResp.TriggerOutcomes)
	}

	// Owner can immediately reselect a bound reviewer without conflict.
	var retryResp DecisionResponse
	testutil.Call(t, testHandler.RequestDecisionHelp, decisionRequest(http.MethodPost, issueID, "/help-decide", map[string]string{
		"decision_id": created.ID, "reviewer_agent_id": boundReviewer,
	})).Want(http.StatusOK).JSON(&retryResp)
	if retryResp.ReviewState != "pending" || retryResp.ReviewerAgentID != boundReviewer {
		t.Fatalf("expected reselection to succeed, got %+v", retryResp)
	}
}

type afterFirstCommitTxStarter struct {
	base     txStarter
	once     sync.Once
	onCommit func()
}

func (s *afterFirstCommitTxStarter) Begin(ctx context.Context) (pgx.Tx, error) {
	tx, err := s.base.Begin(ctx)
	if err != nil {
		return nil, err
	}
	return &afterFirstCommitTx{Tx: tx, starter: s}, nil
}

type afterFirstCommitTx struct {
	pgx.Tx
	starter *afterFirstCommitTxStarter
}

func (t *afterFirstCommitTx) Commit(ctx context.Context) error {
	if err := t.Tx.Commit(ctx); err != nil {
		return err
	}
	t.starter.once.Do(t.starter.onCommit)
	return nil
}

func TestDecisionHelpDecidePostCommitCancelMarksFailedAndAllowsReselection(t *testing.T) {
	requester := createHandlerTestAgent(t, "Cancel Dispatch Requester", nil)
	unboundReviewer := dbfx.Agent(t, "Cancel Unbound Reviewer", "")
	boundReviewer := createHandlerTestAgent(t, "Cancel Bound Reviewer", nil)
	issueID := createCommentTriggerPreviewIssue(t, "Post-commit cancel reviewer dispatch", "agent", requester)

	createReq := decisionRequest(http.MethodPost, issueID, "", map[string]string{
		"owner_id": testUserID,
		"question": "Proceed?",
		"kind":     "go_nogo",
	})
	createReq.Header.Set("X-Actor-Source", "task_token")
	createReq.Header.Set("X-Agent-ID", requester)
	var created DecisionResponse
	testutil.Call(t, testHandler.CreateIssueDecision, createReq).Want(http.StatusCreated).JSON(&created)

	req := decisionRequest(http.MethodPost, issueID, "/help-decide", map[string]string{
		"decision_id": created.ID, "reviewer_agent_id": unboundReviewer,
	})
	reqCtx, cancelReq := context.WithCancel(req.Context())
	defer cancelReq()
	h := *testHandler
	h.TxStarter = &afterFirstCommitTxStarter{
		base:     testHandler.TxStarter,
		onCommit: cancelReq,
	}

	var resp DecisionResponse
	testutil.Call(t, h.RequestDecisionHelp, req.WithContext(reqCtx)).Want(http.StatusOK).JSON(&resp)
	if reqCtx.Err() != context.Canceled {
		t.Fatalf("expected request context to be canceled after commit, got %v", reqCtx.Err())
	}
	if resp.ReviewState != "failed" {
		t.Fatalf("expected response review_state=failed, got %+v", resp)
	}

	issue, err := testHandler.Queries.GetIssue(t.Context(), parseUUID(issueID))
	if err != nil {
		t.Fatalf("get issue: %v", err)
	}
	if got := parseIssueMetadata(issue.Metadata)["decision.review_state"]; got != "failed" {
		t.Fatalf("expected persisted decision.review_state=failed, got %q", got)
	}
	var taskCount int
	if err := testPool.QueryRow(t.Context(), `SELECT count(*) FROM agent_task_queue WHERE issue_id = $1`, issueID).Scan(&taskCount); err != nil {
		t.Fatalf("count tasks: %v", err)
	}
	if taskCount != 0 {
		t.Fatalf("expected no queued tasks for unbound reviewer, got %d", taskCount)
	}

	var retryResp DecisionResponse
	testutil.Call(t, testHandler.RequestDecisionHelp, decisionRequest(http.MethodPost, issueID, "/help-decide", map[string]string{
		"decision_id": created.ID, "reviewer_agent_id": boundReviewer,
	})).Want(http.StatusOK).JSON(&retryResp)
	if retryResp.ReviewState != "pending" || retryResp.ReviewerAgentID != boundReviewer {
		t.Fatalf("expected reselection after post-commit cancel to succeed, got %+v", retryResp)
	}
}

func TestDecisionHelpDecideAuthorizationAndValidation(t *testing.T) {
	requester := createHandlerTestAgent(t, "Auth Requester", nil)
	reviewer := createHandlerTestAgent(t, "Auth Reviewer", nil)
	bystander := createHandlerTestAgent(t, "Auth Bystander", nil)
	issueID := dbfx.Issue(t, "Help me decide auth")

	createReq := decisionRequest(http.MethodPost, issueID, "", map[string]string{
		"owner_id": testUserID,
		"question": "Proceed?",
		"kind":     "go_nogo",
	})
	createReq.Header.Set("X-Actor-Source", "task_token")
	createReq.Header.Set("X-Agent-ID", requester)
	var created DecisionResponse
	testutil.Call(t, testHandler.CreateIssueDecision, createReq).Want(http.StatusCreated).JSON(&created)

	// Agents cannot self-invoke help-decide.
	agentHelp := decisionRequest(http.MethodPost, issueID, "/help-decide", map[string]string{
		"decision_id": created.ID, "reviewer_agent_id": reviewer,
	})
	agentHelp.Header.Set("X-Actor-Source", "task_token")
	agentHelp.Header.Set("X-Agent-ID", requester)
	testutil.Call(t, testHandler.RequestDecisionHelp, agentHelp).Want(http.StatusForbidden)

	// Requester cannot be chosen as its own reviewer.
	testutil.Call(t, testHandler.RequestDecisionHelp, decisionRequest(http.MethodPost, issueID, "/help-decide", map[string]string{
		"decision_id": created.ID, "reviewer_agent_id": requester,
	})).Want(http.StatusBadRequest)

	// Valid request succeeds, duplicate request conflicts.
	var helpResp DecisionResponse
	testutil.Call(t, testHandler.RequestDecisionHelp, decisionRequest(http.MethodPost, issueID, "/help-decide", map[string]string{
		"decision_id": created.ID, "reviewer_agent_id": reviewer,
	})).Want(http.StatusOK).JSON(&helpResp)
	testutil.Call(t, testHandler.RequestDecisionHelp, decisionRequest(http.MethodPost, issueID, "/help-decide", map[string]string{
		"decision_id": created.ID, "reviewer_agent_id": bystander,
	})).Want(http.StatusConflict)

	// Bystander agent and human owner cannot submit the reviewer's verdict.
	bystanderReview := decisionRequest(http.MethodPost, issueID, "/review", map[string]string{
		"decision_id": created.ID, "review_id": helpResp.ReviewID, "choice": "go", "reasoning": "Looks fine",
	})
	bystanderReview.Header.Set("X-Actor-Source", "task_token")
	bystanderReview.Header.Set("X-Agent-ID", bystander)
	testutil.Call(t, testHandler.SubmitDecisionReview, bystanderReview).Want(http.StatusForbidden)
	testutil.Call(t, testHandler.SubmitDecisionReview, decisionRequest(http.MethodPost, issueID, "/review", map[string]string{
		"decision_id": created.ID, "review_id": helpResp.ReviewID, "choice": "go", "reasoning": "Owner cannot impersonate reviewer",
	})).Want(http.StatusForbidden)
}

func buildNearLimitFormQuestions(defaultLabelLen, longestLabelLen, descLen int) []map[string]any {
	questions := make([]map[string]any, 0, 8)
	for i := 1; i <= 8; i++ {
		letter := string(rune('A' + i - 1))
		pad := func(base string, target int) string {
			if len(base) < target {
				base += strings.Repeat("x", target-len(base))
			}
			return base
		}
		midLen := (defaultLabelLen + longestLabelLen) / 2
		desc := strings.Repeat("d", descLen)
		questions = append(questions, map[string]any{
			"id":    "q" + string(rune('0'+i)),
			"title": "Decision question " + string(rune('0'+i)),
			"options": []map[string]any{
				{"label": pad("Default "+letter+" ", defaultLabelLen), "description": desc, "recommended": true},
				{"label": pad("Option "+letter+"-1 ", midLen), "description": desc},
				{"label": pad("Option "+letter+"-2 ", midLen), "description": desc},
				{"label": pad(`Override "`+letter+`"\<long> `, longestLabelLen), "description": desc},
			},
		})
	}
	return questions
}

func TestDecisionFormLifecycleAndMetadataBudget(t *testing.T) {
	existingMeta := testutil.Raw(`'{"pipeline_status":"waiting","pr_number":431,"owner_tag":"pilot-431-budget-check"}'::jsonb`)

	// 1. Near-limit form whose pending JSONB fits <= 8192 bytes in PostgreSQL, but whose longest canonical
	//    answer pushes pg_column_size > 8192 even without a note, must be rejected by the lifecycle preflight
	//    with 400 and leave existing metadata unchanged without writing a pending decision.
	t.Run("rejects near-limit form straddling 8192-byte cap without pending write", func(t *testing.T) {
		issueID := dbfx.Issue(t, "Form over lifecycle budget", testutil.Cols{"metadata": existingMeta})
		straddlingQuestions := buildNearLimitFormQuestions(24, 80, 122)

		// Verify with PostgreSQL's own pg_column_size that pending fits (<= 8192) while answered overflows (> 8192).
		rawQuestions, err := json.Marshal(straddlingQuestions)
		if err != nil {
			t.Fatal(err)
		}
		longestAnswers := make(map[string]string, len(straddlingQuestions))
		for _, q := range straddlingQuestions {
			opts := q["options"].([]map[string]any)
			longestAnswers[q["id"].(string)] = opts[len(opts)-1]["label"].(string)
		}
		rawLongestAnswer, err := json.Marshal(longestAnswers)
		if err != nil {
			t.Fatal(err)
		}
		const sampleTS = "2026-12-25T09:30:00.123456789Z"
		pendingMeta := map[string]any{
			"pipeline_status":       "waiting",
			"pr_number":             431,
			"owner_tag":             "pilot-431-budget-check",
			"decision.id":           uuid.NewString(),
			"decision.state":        "pending",
			"decision.kind":         "form",
			"decision.owner_id":     testUserID,
			"decision.question":     "Approve all 8 defaults?",
			"decision.questions":    string(rawQuestions),
			"decision.requested_by": "member:" + testUserID,
			"decision.requested_at": sampleTS,
			"decision.answer":       "",
			"decision.note":         "",
			"decision.responded_at": "",
			"decision.closed_by":    "",
		}
		answeredMeta := cloneMetadataMap(pendingMeta)
		answeredMeta["decision.state"] = "answered"
		answeredMeta["decision.answer"] = string(rawLongestAnswer)
		answeredMeta["decision.responded_at"] = sampleTS

		pendingJSON, err := json.Marshal(pendingMeta)
		if err != nil {
			t.Fatal(err)
		}
		answeredJSON, err := json.Marshal(answeredMeta)
		if err != nil {
			t.Fatal(err)
		}
		var pendingBytes, answeredBytes int
		if err := testPool.QueryRow(t.Context(),
			`SELECT pg_column_size($1::jsonb), pg_column_size($2::jsonb)`,
			string(pendingJSON), string(answeredJSON),
		).Scan(&pendingBytes, &answeredBytes); err != nil {
			t.Fatal(err)
		}
		t.Logf("straddling fixture pg_column_size: pending=%d answered=%d cap=%d", pendingBytes, answeredBytes, issueMetadataMaxBytes)
		if pendingBytes > issueMetadataMaxBytes || answeredBytes <= issueMetadataMaxBytes {
			t.Fatalf("expected fixture to straddle %d-byte JSONB cap, got pending=%d answered=%d", issueMetadataMaxBytes, pendingBytes, answeredBytes)
		}

		var errResp struct{ Error string }
		testutil.Call(t, testHandler.CreateIssueDecision, decisionRequest(http.MethodPost, issueID, "", map[string]any{
			"question":  "Approve all 8 defaults?",
			"kind":      "form",
			"questions": straddlingQuestions,
		})).Want(http.StatusBadRequest).JSON(&errResp)
		if !strings.Contains(errResp.Error, "once the largest answer and lifecycle fields are reserved") {
			t.Fatalf("expected lifecycle budget preflight error, got %q", errResp.Error)
		}

		issue, err := testHandler.Queries.GetIssue(t.Context(), parseUUID(issueID))
		if err != nil {
			t.Fatal(err)
		}
		meta := parseIssueMetadata(issue.Metadata)
		if _, exists := meta["decision.id"]; exists {
			t.Fatalf("expected no pending decision written on rejection, got metadata: %+v", meta)
		}
		if meta["pipeline_status"] != "waiting" || meta["owner_tag"] != "pilot-431-budget-check" {
			t.Fatalf("expected existing metadata preserved, got: %+v", meta)
		}
	})

	// Helper for a near-limit form that passes the lifecycle budget check (shorter recommended default vs. longer escaped override).
	acceptedQuestions := buildNearLimitFormQuestions(24, 80, 94)

	// 2. Both shorter recommended default and genuinely longer escaped override (each with and without note),
	//    oversized-note rejection, receipt, history, and help-decide/review 400s.
	t.Run("answer default and longest override with and without note plus receipt and history", func(t *testing.T) {
		reviewer := createHandlerTestAgent(t, "Form Reviewer", nil)
		cases := []struct {
			name        string
			pickLongest bool
			withNote    bool
		}{
			{name: "default_without_note", pickLongest: false, withNote: false},
			{name: "default_with_note", pickLongest: false, withNote: true},
			{name: "longest_override_without_note", pickLongest: true, withNote: false},
			{name: "longest_override_with_note", pickLongest: true, withNote: true},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				issueID := dbfx.Issue(t, "Form answer "+tc.name, testutil.Cols{"metadata": existingMeta})
				var pending DecisionResponse
				testutil.Call(t, testHandler.CreateIssueDecision, decisionRequest(http.MethodPost, issueID, "", map[string]any{
					"question":  "Approve rollout defaults?",
					"kind":      "form",
					"questions": acceptedQuestions,
				})).Want(http.StatusCreated).JSON(&pending)

				// Form decisions reject help-decide and review with 400.
				testutil.Call(t, testHandler.RequestDecisionHelp, decisionRequest(http.MethodPost, issueID, "/help-decide", map[string]string{
					"decision_id": pending.ID, "reviewer_agent_id": reviewer,
				})).Want(http.StatusBadRequest)
				reviewReq := decisionRequest(http.MethodPost, issueID, "/review", map[string]string{
					"decision_id": pending.ID, "review_id": uuid.NewString(), "choice": "{}", "reasoning": "Not applicable",
				})
				reviewReq.Header.Set("X-Actor-Source", "task_token")
				reviewReq.Header.Set("X-Agent-ID", reviewer)
				testutil.Call(t, testHandler.SubmitDecisionReview, reviewReq).Want(http.StatusBadRequest)

				// Verify the override label is genuinely longer than the recommended default.
				defaultAnswers := make(map[string]string, len(pending.Questions))
				longestAnswers := make(map[string]string, len(pending.Questions))
				for _, q := range pending.Questions {
					defaultAnswers[q.ID] = q.Options[0].Label
					longestAnswers[q.ID] = q.Options[len(q.Options)-1].Label
				}
				rawDefault, err := json.Marshal(defaultAnswers)
				if err != nil {
					t.Fatal(err)
				}
				rawLongest, err := json.Marshal(longestAnswers)
				if err != nil {
					t.Fatal(err)
				}
				if len(rawLongest) <= len(rawDefault) {
					t.Fatalf("expected longest override (%d bytes) to exceed default (%d bytes)", len(rawLongest), len(rawDefault))
				}

				rawAnswer := rawDefault
				if tc.pickLongest {
					rawAnswer = rawLongest
				}

				// Oversized note exceeding remaining metadata budget must return actionable 400 without corrupting state.
				testutil.Call(t, testHandler.RespondToIssueDecision, decisionRequest(http.MethodPost, issueID, "/respond", map[string]string{
					"decision_id": pending.ID,
					"answer":      string(rawAnswer),
					"note":        strings.Repeat("n", 1900),
				})).Want(http.StatusBadRequest)

				note := ""
				if tc.withNote {
					note = "Confirmed " + tc.name + " after staging soak."
				}
				var answered DecisionResponse
				testutil.Call(t, testHandler.RespondToIssueDecision, decisionRequest(http.MethodPost, issueID, "/respond", map[string]string{
					"decision_id": pending.ID,
					"answer":      string(rawAnswer),
					"note":        note,
				})).Want(http.StatusOK).JSON(&answered)
				if answered.State != "answered" || answered.Answer != string(rawAnswer) || answered.Note != note {
					t.Fatalf("unexpected answered form: %+v", answered)
				}

				// Receipt comment exists and renders numbered Markdown list.
				comment, err := testHandler.Queries.GetCommentInWorkspace(t.Context(), db.GetCommentInWorkspaceParams{
					ID: parseUUID(pending.ID), WorkspaceID: parseUUID(testWorkspaceID),
				})
				if err != nil || !strings.Contains(comment.Content, "1. **Decision question 1**:") {
					t.Fatalf("missing numbered form receipt: err=%v content=%q", err, comment.Content)
				}

				// History returns the answered form decision.
				var history struct{ Items []DecisionResponse }
				testutil.Call(t, inboxWorkspaceHandler(testHandler.ListMyDecisions),
					inboxRequest(http.MethodGet, "/api/decisions?state=answered", testWorkspaceID)).Want(http.StatusOK).JSON(&history)
				found := false
				for _, item := range history.Items {
					if item.ID == pending.ID && item.Kind == "form" && item.Answer == string(rawAnswer) {
						found = true
						break
					}
				}
				if !found {
					t.Fatal("answered form decision missing from history")
				}
			})
		}
	})

	// 3. Dismissal of a near-limit pending form succeeds.
	t.Run("dismiss near-limit form", func(t *testing.T) {
		issueID := dbfx.Issue(t, "Form dismiss near limit", testutil.Cols{"metadata": existingMeta})
		var pending DecisionResponse
		testutil.Call(t, testHandler.CreateIssueDecision, decisionRequest(http.MethodPost, issueID, "", map[string]any{
			"question":  "Approve rollout defaults?",
			"kind":      "form",
			"questions": acceptedQuestions,
		})).Want(http.StatusCreated).JSON(&pending)

		var dismissed DecisionResponse
		testutil.Call(t, testHandler.DismissIssueDecision, decisionRequest(http.MethodPost, issueID, "/dismiss", map[string]string{
			"decision_id": pending.ID,
			"reason":      "Superseded by updated rollout plan.",
		})).Want(http.StatusOK).JSON(&dismissed)
		if dismissed.State != "dismissed" {
			t.Fatalf("expected dismissed state, got %+v", dismissed)
		}
	})

	// 4. Withdrawal with source_comment_id of a near-limit pending form succeeds.
	t.Run("withdraw near-limit form", func(t *testing.T) {
		issueID := dbfx.Issue(t, "Form withdraw near limit", testutil.Cols{"metadata": existingMeta})
		sourceCommentID := dbfx.Comment(t, issueID, "Resolved in thread.")
		var pending DecisionResponse
		testutil.Call(t, testHandler.CreateIssueDecision, decisionRequest(http.MethodPost, issueID, "", map[string]any{
			"question":  "Approve rollout defaults?",
			"kind":      "form",
			"questions": acceptedQuestions,
		})).Want(http.StatusCreated).JSON(&pending)

		var withdrawn DecisionResponse
		testutil.Call(t, testHandler.WithdrawIssueDecision, decisionRequest(http.MethodPost, issueID, "/withdraw", map[string]string{
			"decision_id":       pending.ID,
			"reason":            "Owner confirmed defaults in comment.",
			"source_comment_id": sourceCommentID,
		})).Want(http.StatusOK).JSON(&withdrawn)
		if withdrawn.State != "withdrawn" || withdrawn.SourceCommentID != sourceCommentID {
			t.Fatalf("expected withdrawn state with source_comment_id, got %+v", withdrawn)
		}
	})

	// 5. Terminal issue transition auto-withdraws a near-limit pending form without rolling back status change.
	t.Run("terminal issue transition auto-withdraws near-limit form", func(t *testing.T) {
		issueID := dbfx.Issue(t, "Form auto-close near limit", testutil.Cols{"status": "blocked", "metadata": existingMeta})
		var pending DecisionResponse
		testutil.Call(t, testHandler.CreateIssueDecision, decisionRequest(http.MethodPost, issueID, "", map[string]any{
			"question":  "Approve rollout defaults?",
			"kind":      "form",
			"questions": acceptedQuestions,
		})).Want(http.StatusCreated).JSON(&pending)

		updateReq := testutil.WithURLParams(newRequest(http.MethodPut, "/api/issues/"+issueID, map[string]string{"status": "done"}), "id", issueID)
		testutil.Call(t, testHandler.UpdateIssue, updateReq).Want(http.StatusOK)

		issue, err := testHandler.Queries.GetIssue(t.Context(), parseUUID(issueID))
		if err != nil {
			t.Fatal(err)
		}
		if issue.Status != "done" {
			t.Fatalf("expected issue status done, got %q", issue.Status)
		}
		if got := parseIssueMetadata(issue.Metadata)["decision.state"]; got != "withdrawn" {
			t.Fatalf("expected decision.state=withdrawn on terminal issue transition, got %q", got)
		}
	})
}

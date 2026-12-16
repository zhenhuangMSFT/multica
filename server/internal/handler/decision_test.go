package handler

import (
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"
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

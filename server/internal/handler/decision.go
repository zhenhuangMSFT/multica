package handler

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/multica-ai/multica/server/internal/logger"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

type DecisionResponse struct {
	ID              string                  `json:"id"`
	IssueID         string                  `json:"issue_id"`
	Identifier      string                  `json:"identifier"`
	Title           string                  `json:"title"`
	OwnerID         string                  `json:"owner_id"`
	Question        string                  `json:"question"`
	Kind            string                  `json:"kind"`
	Options         []string                `json:"options,omitempty"`
	State           string                  `json:"state"`
	RequestedAt     string                  `json:"requested_at"`
	RequestedBy     string                  `json:"requested_by"`
	Context         string                  `json:"context"`
	Recommendation  string                  `json:"recommendation"`
	Consequences    string                  `json:"consequences"`
	Answer          string                  `json:"answer"`
	Note            string                  `json:"note"`
	RespondedAt     string                  `json:"responded_at"`
	TriggerOutcomes []CommentTriggerOutcome `json:"trigger_outcomes,omitempty"`
}

func decisionFromMetadata(issueID, identifier, title string, metadata map[string]any) DecisionResponse {
	text := func(key string) string {
		value, _ := metadata["decision."+key].(string)
		return value
	}
	var options []string
	if text("kind") == "choice" && text("options") != "" {
		options = strings.Split(text("options"), "\n")
	}
	return DecisionResponse{
		Options: options,
		ID:      text("id"), IssueID: issueID, Identifier: identifier, Title: title,
		OwnerID: text("owner_id"), Question: text("question"), Kind: text("kind"),
		State: text("state"), RequestedAt: text("requested_at"), RequestedBy: text("requested_by"),
		Answer: text("answer"), Note: text("note"), RespondedAt: text("responded_at"),
		Context: text("context"), Recommendation: text("recommendation"), Consequences: text("consequences"),
	}
}

func (h *Handler) ListMyDecisions(w http.ResponseWriter, r *http.Request) {
	userID, ok := requireUserID(w, r)
	if !ok {
		return
	}
	wsID, ok := parseUUIDOrBadRequest(w, ctxWorkspaceID(r.Context()), "workspace id")
	if !ok {
		return
	}
	state := r.URL.Query().Get("state")
	if state == "" {
		state = "pending"
	}
	if state != "pending" && state != "answered" {
		writeError(w, http.StatusBadRequest, "state must be pending or answered")
		return
	}
	var after int64
	afterID := ""
	if value := r.URL.Query().Get("after"); value != "" {
		parts := strings.SplitN(value, ":", 2)
		var err error
		after, err = strconv.ParseInt(parts[0], 10, 32)
		if err != nil || after < 0 {
			writeError(w, http.StatusBadRequest, "after must be a non-negative issue number")
			return
		}
		afterID = "~"
		if len(parts) == 2 {
			if _, ok := parseUUIDOrBadRequest(w, parts[1], "cursor decision id"); !ok {
				return
			}
			afterID = parts[1]
		}
	}
	rows, err := h.Queries.ListMyDecisions(r.Context(), db.ListMyDecisionsParams{
		WorkspaceID: wsID, OwnerID: userID, State: state, AfterNumber: int32(after), AfterID: afterID,
	})
	if err != nil {
		slog.Warn("list decisions failed", append(logger.RequestAttrs(r), "error", err)...)
		writeError(w, http.StatusInternalServerError, "failed to list decisions")
		return
	}
	items := make([]DecisionResponse, 0, 50)
	next := ""
	if len(rows) > 50 {
		next = strconv.Itoa(int(rows[49].Number)) + ":" +
			decisionFromMetadata("", "", "", parseIssueMetadata(rows[49].Metadata)).ID
		rows = rows[:50]
	}
	for _, row := range rows {
		items = append(items, decisionFromMetadata(uuidToString(row.ID),
			fmt.Sprintf("%s-%d", row.IssuePrefix, row.Number), row.Title, parseIssueMetadata(row.Metadata)))
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "next_cursor": next})
}

func (h *Handler) CreateIssueDecision(w http.ResponseWriter, r *http.Request) {
	r = h.withWakeupActor(r)
	var req struct {
		OwnerID        string   `json:"owner_id"`
		Question       string   `json:"question"`
		Kind           string   `json:"kind"`
		Options        []string `json:"options"`
		Context        string   `json:"context"`
		Recommendation string   `json:"recommendation"`
		Consequences   string   `json:"consequences"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	req.Question = strings.TrimSpace(req.Question)
	if req.Question == "" || len(req.Question) > 2000 {
		writeError(w, http.StatusBadRequest, "question is required (max 2000 bytes)")
		return
	}
	options, err := protocol.NormalizeDecisionOptions(req.Kind, req.Options)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	req.Context, req.Recommendation, req.Consequences = strings.TrimSpace(req.Context), strings.TrimSpace(req.Recommendation), strings.TrimSpace(req.Consequences)
	if len(req.Context) > 1200 || len(req.Recommendation) > 1200 || len(req.Consequences) > 1200 {
		writeError(w, http.StatusBadRequest, "context, recommendation and consequences must not exceed 1200 bytes")
		return
	}
	issue, ok := h.loadIssueForUser(w, r, chi.URLParam(r, "id"))
	if !ok {
		return
	}
	if req.Context == "" {
		req.Context, _ = summarizeContent(issue.Description.String)
	}
	current := decisionFromMetadata(uuidToString(issue.ID), "", issue.Title, parseIssueMetadata(issue.Metadata))
	userID, ok := requireUserID(w, r)
	if !ok {
		return
	}
	actorType, actorID := h.resolveActor(r, userID, uuidToString(issue.WorkspaceID))
	if req.OwnerID == "" && actorType == "member" && !isMachineCredentialActor(r) {
		req.OwnerID = userID
	}
	ownerID, ok := parseUUIDOrBadRequest(w, req.OwnerID, "owner_id")
	if !ok {
		return
	}
	if _, err := h.Queries.GetMemberByUserAndWorkspace(r.Context(), db.GetMemberByUserAndWorkspaceParams{
		UserID: ownerID, WorkspaceID: issue.WorkspaceID,
	}); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeError(w, http.StatusBadRequest, "decision owner must be a workspace member")
		} else {
			slog.Warn("decision owner lookup failed", append(logger.RequestAttrs(r), "error", err)...)
			writeError(w, http.StatusInternalServerError, "failed to validate decision owner")
		}
		return
	}
	fields := map[string]string{
		"decision.id": randomID(), "decision.owner_id": uuidToString(ownerID),
		"decision.question": req.Question, "decision.kind": req.Kind, "decision.state": "pending",
		"decision.requested_at": time.Now().UTC().Format(time.RFC3339Nano),
		"decision.requested_by": actorType + ":" + actorID,
		"decision.answer":       "", "decision.note": "", "decision.responded_at": "",
		"decision.context": req.Context, "decision.recommendation": req.Recommendation, "decision.consequences": req.Consequences,
	}
	// Issue metadata is scalar. Clear previous choices on non-choice follow-ups.
	if len(options) > 0 || current.Kind == "choice" {
		fields["decision.options"] = strings.Join(options, "\n")
	}
	patch, err := json.Marshal(fields)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to encode decision")
		return
	}
	updated, err := wakeupWrite(h, r, func(q *db.Queries) (db.CreateIssueDecisionRow, error) {
		updated, err := q.CreateIssueDecision(r.Context(), db.CreateIssueDecisionParams{
			ID: issue.ID, WorkspaceID: issue.WorkspaceID, Patch: patch, PreviousID: current.ID,
		})
		if err != nil || current.State != "answered" {
			return updated, err
		}
		previousID, err := util.ParseUUID(current.ID)
		if err != nil {
			return updated, err
		}
		existing, lookupErr := q.GetCommentInWorkspace(r.Context(), db.GetCommentInWorkspaceParams{
			ID: previousID, WorkspaceID: issue.WorkspaceID,
		})
		if lookupErr == nil {
			if existing.IssueID == issue.ID && existing.Type == "system" && strings.HasPrefix(existing.Content, decisionReceiptPrefix) {
				return updated, nil
			}
			return updated, errors.New("previous decision receipt identity conflict")
		}
		if !errors.Is(lookupErr, pgx.ErrNoRows) {
			return updated, lookupErr
		}
		// Preserve answered metadata created before issue receipts were introduced.
		content, err := decisionReceiptContent(parseIssueMetadata(issue.Metadata), "")
		if err != nil {
			return updated, err
		}
		previousOwner, err := util.ParseUUID(current.OwnerID)
		if err != nil {
			return updated, err
		}
		_, err = q.InsertDecisionReceipt(r.Context(), db.InsertDecisionReceiptParams{
			ID: previousID, IssueID: issue.ID, WorkspaceID: issue.WorkspaceID, AuthorID: previousOwner,
			DecisionID: previousID, Content: content,
		})
		return updated, err
	})
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusConflict, "reopen closed issues before requesting a decision; otherwise refresh and check for a pending decision or metadata key limit")
		return
	}
	if err != nil {
		h.decisionWriteError(w, r, err)
		return
	}
	metadata := parseIssueMetadata(updated.Metadata)
	h.publish(protocol.EventIssueMetadataChanged, uuidToString(issue.WorkspaceID), actorType, actorID, map[string]any{
		"issue_id": uuidToString(issue.ID), "metadata": metadata, "issue_revision": updated.Revision,
	})
	writeJSON(w, http.StatusCreated, decisionFromMetadata(uuidToString(issue.ID), "", issue.Title, metadata))
}

func validateDecisionAnswer(current DecisionResponse, answer, note string, writeIn bool) error {
	if len(note) > 2000 || len(answer) > 2000 {
		return errors.New("answer and note must not exceed 2000 bytes")
	}
	if writeIn && current.Kind != "choice" {
		return errors.New("write-in answers are only available for choice decisions")
	}
	switch current.Kind {
	case "choice":
		if len(current.Options) < 2 || answer == "" || (!writeIn && !slices.Contains(current.Options, answer)) {
			return errors.New("select a listed option or enter a write-in answer")
		}
	case "go_nogo":
		if answer != "go" && answer != "no_go" {
			return errors.New("answer must be go or no_go")
		}
	case "input":
		if strings.TrimSpace(answer) == "" {
			return errors.New("input is required")
		}
	default:
		return errors.New("unknown decision kind")
	}
	return nil
}

func (h *Handler) RespondToIssueDecision(w http.ResponseWriter, r *http.Request) {
	if isMachineCredentialActor(r) {
		writeError(w, http.StatusForbidden, "only human members can answer decisions")
		return
	}
	r = h.withWakeupActor(r)
	var req struct {
		DecisionID string `json:"decision_id"`
		Answer     string `json:"answer"`
		WriteIn    bool   `json:"write_in"`
		Note       string `json:"note"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	issue, ok := h.loadIssueForUser(w, r, chi.URLParam(r, "id"))
	if !ok {
		return
	}
	userID, ok := requireUserID(w, r)
	if !ok {
		return
	}
	actorType, _ := h.resolveActor(r, userID, uuidToString(issue.WorkspaceID))
	current := decisionFromMetadata(uuidToString(issue.ID), "", issue.Title, parseIssueMetadata(issue.Metadata))
	if actorType != "member" || current.OwnerID != userID {
		writeError(w, http.StatusForbidden, "only the requested member can answer this decision")
		return
	}
	if req.DecisionID == "" || current.ID != req.DecisionID || current.State != "pending" {
		writeError(w, http.StatusConflict, "decision changed or was already answered; refresh before responding")
		return
	}
	decisionID, ok := parseUUIDOrBadRequest(w, req.DecisionID, "decision id")
	if !ok {
		return
	}
	req.Answer, req.Note = strings.TrimSpace(req.Answer), strings.TrimSpace(req.Note)
	if err := validateDecisionAnswer(current, req.Answer, req.Note, req.WriteIn); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	patch, err := json.Marshal(map[string]string{
		"decision.state": "answered", "decision.answer": req.Answer, "decision.note": req.Note,
		"decision.responded_at": time.Now().UTC().Format(time.RFC3339Nano),
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to encode decision response")
		return
	}
	var receipt db.Comment
	updated, err := wakeupWrite(h, r, func(q *db.Queries) (db.RespondToIssueDecisionRow, error) {
		updated, err := q.RespondToIssueDecision(r.Context(), db.RespondToIssueDecisionParams{
			ID: issue.ID, WorkspaceID: issue.WorkspaceID, OwnerID: userID, DecisionID: req.DecisionID, Patch: patch,
		})
		if err != nil {
			return updated, err
		}
		metadata := parseIssueMetadata(updated.Metadata)
		content, err := decisionReceiptContent(metadata, current.RequestedBy)
		if err != nil {
			return updated, err
		}
		receipt, err = q.InsertDecisionReceipt(r.Context(), db.InsertDecisionReceiptParams{
			ID: decisionID, IssueID: issue.ID, WorkspaceID: issue.WorkspaceID,
			AuthorID: parseUUID(userID), DecisionID: decisionID, Content: content,
		})
		return updated, err
	})
	if err != nil {
		h.decisionWriteError(w, r, err)
		return
	}
	metadata := parseIssueMetadata(updated.Metadata)
	h.publish(protocol.EventIssueMetadataChanged, uuidToString(issue.WorkspaceID), "member", userID, map[string]any{
		"issue_id": uuidToString(issue.ID), "metadata": metadata, "issue_revision": updated.Revision,
	})
	resp := decisionFromMetadata(uuidToString(issue.ID), "", issue.Title, metadata)
	h.publish(protocol.EventCommentCreated, uuidToString(issue.WorkspaceID), "member", userID, map[string]any{
		"comment": commentToResponse(receipt, nil, nil), "issue_title": issue.Title,
		"issue_assignee_type": textToPtr(issue.AssigneeType), "issue_assignee_id": uuidToPtr(issue.AssigneeID),
		"issue_status":   issue.Status,
		"issue_revision": updated.Revision,
	})
	if strings.HasPrefix(current.RequestedBy, "agent:") {
		resp.TriggerOutcomes = h.triggerTasksForComment(r.Context(), issue, receipt, nil, "member", userID, userID, nil, nil)
	}
	writeJSON(w, http.StatusOK, resp)
}

const decisionReceiptPrefix = "<!--multica-decision:"

func decisionReceiptContent(metadata map[string]any, requestedBy string) (string, error) {
	snapshot := make(map[string]any)
	for key, value := range metadata {
		if strings.HasPrefix(key, "decision.") {
			snapshot[key] = value
		}
	}
	data, err := json.Marshal(snapshot)
	if err != nil {
		return "", err
	}
	decision := decisionFromMetadata("", "", "", metadata)
	answer := decision.Answer
	if decision.Kind == "go_nogo" {
		if answer == "go" {
			answer = "Go"
		} else {
			answer = "No-go"
		}
	}
	// Quote user text so answers cannot introduce dispatching mention links.
	quote := func(text string) string {
		text = strings.ReplaceAll(text, "mention://", "mention&#58;//")
		return "> " + strings.ReplaceAll(text, "\n", "\n> ")
	}
	content := decisionReceiptPrefix + strings.ReplaceAll(string(data), "mention://", `mention:\/\/`) + "-->\n\n## Decision answered\n\n" +
		quote(decision.Question) + "\n\n**Answer:**\n\n" + quote(answer) +
		"\n\n**Note:**\n\n" + quote(decision.Note) +
		"\n\nAnswered by member `" + decision.OwnerID + "` at " + decision.RespondedAt + "."
	if strings.HasPrefix(requestedBy, "agent:") {
		agentID := strings.TrimPrefix(requestedBy, "agent:")
		if _, err := util.ParseUUID(agentID); err != nil {
			return "", err
		}
		content += "\n\n[Requesting agent](mention://agent/" + agentID + ") The requested decision is recorded above. Continue within the issue's existing authority; this is not blanket merge or deployment permission."
	}
	return content, nil
}

func (h *Handler) decisionWriteError(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusConflict, "a decision is pending, changed, or metadata has reached its key limit; refresh before retrying")
		return
	}
	if isCheckViolation(err) {
		writeError(w, http.StatusBadRequest, "decision exceeds the issue metadata size limit")
		return
	}
	slog.Warn("decision write failed", append(logger.RequestAttrs(r), "error", err)...)
	writeError(w, http.StatusInternalServerError, "failed to save decision")
}

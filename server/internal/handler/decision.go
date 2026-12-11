package handler

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/multica-ai/multica/server/internal/logger"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

type DecisionResponse struct {
	ID          string `json:"id"`
	IssueID     string `json:"issue_id"`
	Identifier  string `json:"identifier"`
	Title       string `json:"title"`
	OwnerID     string `json:"owner_id"`
	Question    string `json:"question"`
	Kind        string `json:"kind"`
	State       string `json:"state"`
	RequestedAt string `json:"requested_at"`
	RequestedBy string `json:"requested_by"`
	Answer      string `json:"answer"`
	Note        string `json:"note"`
	RespondedAt string `json:"responded_at"`
}

func decisionFromMetadata(issueID, identifier, title string, metadata map[string]any) DecisionResponse {
	text := func(key string) string {
		value, _ := metadata["decision."+key].(string)
		return value
	}
	return DecisionResponse{
		ID: text("id"), IssueID: issueID, Identifier: identifier, Title: title,
		OwnerID: text("owner_id"), Question: text("question"), Kind: text("kind"),
		State: text("state"), RequestedAt: text("requested_at"), RequestedBy: text("requested_by"),
		Answer: text("answer"), Note: text("note"), RespondedAt: text("responded_at"),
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
	if value := r.URL.Query().Get("after"); value != "" {
		var err error
		after, err = strconv.ParseInt(value, 10, 32)
		if err != nil || after < 0 {
			writeError(w, http.StatusBadRequest, "after must be a non-negative issue number")
			return
		}
	}
	rows, err := h.Queries.ListMyDecisions(r.Context(), db.ListMyDecisionsParams{
		WorkspaceID: wsID, OwnerID: userID, State: state, AfterNumber: int32(after),
	})
	if err != nil {
		slog.Warn("list decisions failed", append(logger.RequestAttrs(r), "error", err)...)
		writeError(w, http.StatusInternalServerError, "failed to list decisions")
		return
	}
	items := make([]DecisionResponse, 0, 50)
	next := ""
	if len(rows) > 50 {
		next = strconv.Itoa(int(rows[49].Number))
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
		OwnerID  string `json:"owner_id"`
		Question string `json:"question"`
		Kind     string `json:"kind"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	req.Question = strings.TrimSpace(req.Question)
	if req.Question == "" || len(req.Question) > 2000 || (req.Kind != "go_nogo" && req.Kind != "input") {
		writeError(w, http.StatusBadRequest, "question is required (max 2000 bytes); kind must be go_nogo or input")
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
	patch, err := json.Marshal(map[string]string{
		"decision.id": randomID(), "decision.owner_id": uuidToString(ownerID),
		"decision.question": req.Question, "decision.kind": req.Kind, "decision.state": "pending",
		"decision.requested_at": time.Now().UTC().Format(time.RFC3339Nano),
		"decision.requested_by": actorType + ":" + actorID,
		"decision.answer":       "", "decision.note": "", "decision.responded_at": "",
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to encode decision")
		return
	}
	updated, err := wakeupWrite(h, r, func(q *db.Queries) (db.CreateIssueDecisionRow, error) {
		return q.CreateIssueDecision(r.Context(), db.CreateIssueDecisionParams{
			ID: issue.ID, WorkspaceID: issue.WorkspaceID, Patch: patch,
		})
	})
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

func validateDecisionAnswer(kind, answer, note string) error {
	if len(note) > 2000 || len(answer) > 2000 {
		return errors.New("answer and note must not exceed 2000 bytes")
	}
	switch kind {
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
	req.Answer, req.Note = strings.TrimSpace(req.Answer), strings.TrimSpace(req.Note)
	if err := validateDecisionAnswer(current.Kind, req.Answer, req.Note); err != nil {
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
	updated, err := wakeupWrite(h, r, func(q *db.Queries) (db.RespondToIssueDecisionRow, error) {
		return q.RespondToIssueDecision(r.Context(), db.RespondToIssueDecisionParams{
			ID: issue.ID, WorkspaceID: issue.WorkspaceID, OwnerID: userID, DecisionID: req.DecisionID, Patch: patch,
		})
	})
	if err != nil {
		h.decisionWriteError(w, r, err)
		return
	}
	metadata := parseIssueMetadata(updated.Metadata)
	h.publish(protocol.EventIssueMetadataChanged, uuidToString(issue.WorkspaceID), "member", userID, map[string]any{
		"issue_id": uuidToString(issue.ID), "metadata": metadata, "issue_revision": updated.Revision,
	})
	writeJSON(w, http.StatusOK, decisionFromMetadata(uuidToString(issue.ID), "", issue.Title, metadata))
}

func (h *Handler) decisionWriteError(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusConflict, "decision already exists, changed, or metadata has reached its key limit")
		return
	}
	if isCheckViolation(err) {
		writeError(w, http.StatusBadRequest, "decision exceeds the issue metadata size limit")
		return
	}
	slog.Warn("decision write failed", append(logger.RequestAttrs(r), "error", err)...)
	writeError(w, http.StatusInternalServerError, "failed to save decision")
}

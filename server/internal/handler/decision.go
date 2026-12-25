package handler

import (
	"context"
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
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/logger"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

type DecisionResponse struct {
	ID                string                  `json:"id"`
	IssueID           string                  `json:"issue_id"`
	Identifier        string                  `json:"identifier"`
	Title             string                  `json:"title"`
	IssueStatus       string                  `json:"issue_status,omitempty"`
	OwnerID           string                  `json:"owner_id"`
	Question          string                  `json:"question"`
	Kind              string                      `json:"kind"`
	Options           []string                    `json:"options,omitempty"`
	Questions         []protocol.DecisionQuestion `json:"questions,omitempty"`
	State             string                      `json:"state"`
	RequestedAt       string                  `json:"requested_at"`
	RequestedBy       string                  `json:"requested_by"`
	Context           string                  `json:"context"`
	Recommendation    string                  `json:"recommendation"`
	RecommendedChoice string                  `json:"recommended_choice,omitempty"`
	Consequences      string                  `json:"consequences"`
	Answer            string                  `json:"answer"`
	Note              string                  `json:"note"`
	RespondedAt       string                  `json:"responded_at"`
	ClosedBy          string                  `json:"closed_by,omitempty"`
	SourceCommentID   string                  `json:"source_comment_id,omitempty"`
	ReviewID          string                  `json:"review_id,omitempty"`
	ReviewState       string                  `json:"review_state,omitempty"`
	ReviewerAgentID   string                  `json:"reviewer_agent_id,omitempty"`
	ReviewerChoice    string                  `json:"reviewer_choice,omitempty"`
	ReviewerNote      string                  `json:"reviewer_note,omitempty"`
	ReviewedAt        string                  `json:"reviewed_at,omitempty"`
	Stale             bool                    `json:"stale,omitempty"`
	StaleReason       string                  `json:"stale_reason,omitempty"`
	StalePreview      string                  `json:"stale_preview,omitempty"`
	StaleCommentAt    string                  `json:"stale_comment_at,omitempty"`
	TriggerOutcomes   []CommentTriggerOutcome `json:"trigger_outcomes,omitempty"`
}

func isTerminalDecisionState(state string) bool {
	return state == "answered" || state == "dismissed" || state == "withdrawn"
}

func truncateStalePreview(raw string, maxRunes int) string {
	collapsed := strings.Join(strings.Fields(raw), " ")
	runes := []rune(collapsed)
	if len(runes) <= maxRunes {
		return collapsed
	}
	return string(runes[:maxRunes-1]) + "…"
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
	var questions []protocol.DecisionQuestion
	if text("kind") == "form" && text("questions") != "" {
		questions = protocol.ParseDecisionQuestions(text("questions"))
	}
	return DecisionResponse{
		Options: options, Questions: questions,
		ID: text("id"), IssueID: issueID, Identifier: identifier, Title: title,
		OwnerID: text("owner_id"), Question: text("question"), Kind: text("kind"),
		State: text("state"), RequestedAt: text("requested_at"), RequestedBy: text("requested_by"),
		Answer: text("answer"), Note: text("note"), RespondedAt: text("responded_at"),
		ClosedBy: text("closed_by"), SourceCommentID: text("source_comment_id"),
		Context: text("context"), Recommendation: text("recommendation"),
		RecommendedChoice: text("recommended_choice"), Consequences: text("consequences"),
		ReviewID: text("review_id"), ReviewState: text("review_state"), ReviewerAgentID: text("reviewer_agent_id"),
		ReviewerChoice: text("reviewer_choice"), ReviewerNote: text("reviewer_note"),
		ReviewedAt: text("reviewed_at"),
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
	switch state {
	case "pending", "history", "answered", "dismissed", "withdrawn":
	default:
		writeError(w, http.StatusBadRequest, "state must be pending, history, answered, dismissed or withdrawn")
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
		meta := parseIssueMetadata(row.Metadata)
		item := decisionFromMetadata(uuidToString(row.ID),
			fmt.Sprintf("%s-%d", row.IssuePrefix, row.Number), row.Title, meta)
		item.IssueStatus = row.IssueStatus
		if item.State == "pending" {
			ownerCommented := row.LatestOwnerCommentAt.Valid
			requestedStatus, _ := meta["decision.requested_status"].(string)
			issueProgressed := row.IssueStatus == "in_review" || (requestedStatus == "blocked" && row.IssueStatus != "blocked")
			if ownerCommented || issueProgressed {
				item.Stale = true
				switch {
				case ownerCommented && issueProgressed:
					item.StaleReason = "owner_commented_and_issue_progressed"
				case ownerCommented:
					item.StaleReason = "owner_commented"
				default:
					item.StaleReason = "issue_progressed"
				}
				if ownerCommented {
					item.StalePreview = truncateStalePreview(row.LatestOwnerCommentContent, 200)
					item.StaleCommentAt = row.LatestOwnerCommentAt.Time.UTC().Format(time.RFC3339)
				}
			}
		}
		items = append(items, item)
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "next_cursor": next})
}

func (h *Handler) CreateIssueDecision(w http.ResponseWriter, r *http.Request) {
	r = h.withWakeupActor(r)
	var req struct {
		OwnerID           string   `json:"owner_id"`
		Question          string   `json:"question"`
		Kind              string   `json:"kind"`
		Options           []string                    `json:"options"`
		Questions         []protocol.DecisionQuestion `json:"questions"`
		Context           string                      `json:"context"`
		Recommendation    string                      `json:"recommendation"`
		RecommendedChoice string                      `json:"recommended_choice"`
		Consequences      string                      `json:"consequences"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32768)).Decode(&req); err != nil {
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
	questions, err := protocol.NormalizeDecisionQuestions(req.Kind, req.Questions)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	recommendedChoice, err := protocol.NormalizeDecisionRecommendedChoice(req.Kind, options, req.RecommendedChoice)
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
		"decision.requested_at":     time.Now().UTC().Format(time.RFC3339Nano),
		"decision.requested_by":     actorType + ":" + actorID,
		"decision.requested_status": issue.Status,
		"decision.answer":           "", "decision.note": "", "decision.responded_at": "",
		"decision.context": req.Context, "decision.recommendation": req.Recommendation, "decision.consequences": req.Consequences,
	}
	if current.ClosedBy != "" {
		fields["decision.closed_by"] = ""
	}
	if current.SourceCommentID != "" {
		fields["decision.source_comment_id"] = ""
	}
	if recommendedChoice != "" || current.RecommendedChoice != "" {
		fields["decision.recommended_choice"] = recommendedChoice
	}
	if current.ReviewID != "" || current.ReviewState != "" || current.ReviewerAgentID != "" || current.ReviewerChoice != "" || current.ReviewerNote != "" || current.ReviewedAt != "" {
		fields["decision.review_id"] = ""
		fields["decision.review_state"] = ""
		fields["decision.reviewer_agent_id"] = ""
		fields["decision.reviewer_choice"] = ""
		fields["decision.reviewer_note"] = ""
		fields["decision.reviewed_at"] = ""
	}
	// Issue metadata is scalar. Clear previous choices/questions on follow-ups.
	if len(options) > 0 || current.Kind == "choice" {
		fields["decision.options"] = strings.Join(options, "\n")
	}
	if len(questions) > 0 {
		encodedQuestions, err := json.Marshal(questions)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to encode decision questions")
			return
		}
		fields["decision.questions"] = string(encodedQuestions)
	} else if current.Kind == "form" {
		fields["decision.questions"] = ""
	}
	if err := checkDecisionLifecycleMetadataBudget(parseIssueMetadata(issue.Metadata), fields, req.Kind, options, questions); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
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
		if err != nil || !isTerminalDecisionState(current.State) {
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
			ID: previousID, IssueID: issue.ID, WorkspaceID: issue.WorkspaceID, AuthorType: "member", AuthorID: previousOwner,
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

const (
	issueMetadataMaxBytes         = 8192
	decisionTimestampReserveBytes = 35  // RFC3339Nano UTC timestamp
	decisionClosedByReserveBytes  = 44  // "member:" + 36-byte UUID (or "system:issue_status")
	decisionSourceCommentReserve  = 36  // UUID
	decisionMinLifecycleNoteBytes = 128 // guarantees brief note/withdrawal reason and auto-close
	decisionJSONBAlignmentMargin  = 32  // safety cushion for PostgreSQL JSONB varlena/numeric alignment
)

func cloneMetadataMap(src map[string]any) map[string]any {
	dst := make(map[string]any, len(src)+16)
	for k, v := range src {
		dst[k] = v
	}
	return dst
}

// estimateIssueMetadataJSONBBytes returns a conservative upper bound on
// PostgreSQL's pg_column_size(metadata) for a flat primitive JSONB object.
func estimateIssueMetadataJSONBBytes(metadata map[string]any) int {
	// 4-byte varlena header + 4-byte JsonbContainer header
	total := 8
	for k, v := range metadata {
		// 4-byte key JEntry + 4-byte value JEntry + UTF-8 key bytes
		total += 8 + len(k)
		switch val := v.(type) {
		case string:
			total += len(val)
		case bool, nil:
			// stored inline in JEntry
		case float64, int, int64, json.Number:
			total += 20
		default:
			if raw, err := json.Marshal(val); err == nil {
				total += len(raw) + 16
			} else {
				total += 64
			}
		}
	}
	return total
}

func maxCanonicalFormAnswer(questions []protocol.DecisionQuestion) (string, error) {
	worst := make(map[string]string, len(questions))
	for _, q := range questions {
		longestLabel := ""
		longestEncoded := -1
		for _, opt := range q.Options {
			raw, err := json.Marshal(opt.Label)
			if err != nil {
				return "", err
			}
			if len(raw) > longestEncoded {
				longestEncoded = len(raw)
				longestLabel = opt.Label
			}
		}
		worst[q.ID] = longestLabel
	}
	raw, err := json.Marshal(worst)
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

// checkDecisionLifecycleMetadataBudget ensures an accepted pending decision
// leaves enough room in the 8,192-byte issue metadata JSONB cap for every
// terminal transition (largest canonical answer, dismissal, manual withdrawal,
// and automatic withdrawal on issue closure).
func checkDecisionLifecycleMetadataBudget(existing map[string]any, pendingFields map[string]string, kind string, options []string, questions []protocol.DecisionQuestion) error {
	base := cloneMetadataMap(existing)
	for k, v := range pendingFields {
		base[k] = v
	}

	// 1. Worst-case answered state.
	answered := cloneMetadataMap(base)
	answered["decision.state"] = "answered"
	answered["decision.responded_at"] = strings.Repeat("0", decisionTimestampReserveBytes)
	answered["decision.note"] = strings.Repeat("n", decisionMinLifecycleNoteBytes)
	switch kind {
	case "form":
		worstAnswer, err := maxCanonicalFormAnswer(questions)
		if err != nil {
			return errors.New("failed to estimate form answer size")
		}
		if len(worstAnswer) > 4000 {
			return errors.New("form questions can produce an answer exceeding the 4000-byte limit; shorten question IDs or option labels")
		}
		answered["decision.answer"] = worstAnswer
	case "choice":
		longest := ""
		for _, opt := range options {
			if len(opt) > len(longest) {
				longest = opt
			}
		}
		answered["decision.answer"] = longest
	case "go_nogo":
		answered["decision.answer"] = "no_go"
	case "input":
		answered["decision.answer"] = strings.Repeat("a", decisionMinLifecycleNoteBytes)
	}
	if size := estimateIssueMetadataJSONBBytes(answered) + decisionJSONBAlignmentMargin; size > issueMetadataMaxBytes {
		return fmt.Errorf("decision exceeds the issue metadata budget by %d bytes once the largest answer and lifecycle fields are reserved; shorten questions, descriptions, or context", size-issueMetadataMaxBytes)
	}

	// 2. Worst-case closed state (dismissal, withdrawal with source_comment_id, or auto-withdraw on issue close).
	closed := cloneMetadataMap(base)
	closed["decision.state"] = "withdrawn"
	closed["decision.answer"] = ""
	closed["decision.responded_at"] = strings.Repeat("0", decisionTimestampReserveBytes)
	closed["decision.closed_by"] = strings.Repeat("c", decisionClosedByReserveBytes)
	closed["decision.source_comment_id"] = strings.Repeat("s", decisionSourceCommentReserve)
	closed["decision.note"] = strings.Repeat("n", decisionMinLifecycleNoteBytes)
	if size := estimateIssueMetadataJSONBBytes(closed) + decisionJSONBAlignmentMargin; size > issueMetadataMaxBytes {
		return fmt.Errorf("decision exceeds the issue metadata budget by %d bytes once closure metadata is reserved; shorten questions, descriptions, or context", size-issueMetadataMaxBytes)
	}
	return nil
}

func availableDecisionNoteBytes(existing map[string]any, patchFields map[string]string) int {
	merged := cloneMetadataMap(existing)
	for k, v := range patchFields {
		merged[k] = v
	}
	merged["decision.note"] = ""
	remaining := issueMetadataMaxBytes - (estimateIssueMetadataJSONBBytes(merged) + decisionJSONBAlignmentMargin)
	if remaining < 0 {
		return 0
	}
	if remaining > 2000 {
		return 2000
	}
	return remaining
}

func validateDecisionAnswer(current DecisionResponse, answer, note string, writeIn bool) (string, error) {
	maxAnswerBytes := 2000
	if current.Kind == "form" {
		maxAnswerBytes = 4000
	}
	if len(note) > 2000 || len(answer) > maxAnswerBytes {
		return "", errors.New("answer and note must not exceed allowed size")
	}
	if writeIn && current.Kind != "choice" {
		return "", errors.New("write-in answers are only available for choice decisions")
	}
	switch current.Kind {
	case "choice":
		if len(current.Options) < 2 || answer == "" || (!writeIn && !slices.Contains(current.Options, answer)) {
			return "", errors.New("select a listed option or enter a write-in answer")
		}
		return answer, nil
	case "go_nogo":
		if answer != "go" && answer != "no_go" {
			return "", errors.New("answer must be go or no_go")
		}
		return answer, nil
	case "input":
		if strings.TrimSpace(answer) == "" {
			return "", errors.New("input is required")
		}
		return answer, nil
	case "form":
		canonical, _, err := protocol.ValidateFormDecisionAnswer(current.Questions, answer)
		if err != nil {
			return "", err
		}
		return canonical, nil
	default:
		return "", errors.New("unknown decision kind")
	}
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
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16384)).Decode(&req); err != nil {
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
	canonicalAnswer, err := validateDecisionAnswer(current, req.Answer, req.Note, req.WriteIn)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	patchFields := map[string]string{
		"decision.state": "answered", "decision.answer": canonicalAnswer, "decision.note": req.Note,
		"decision.responded_at": time.Now().UTC().Format(time.RFC3339Nano),
	}
	if maxNote := availableDecisionNoteBytes(parseIssueMetadata(issue.Metadata), patchFields); len(req.Note) > maxNote {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("note exceeds remaining issue metadata space (max %d bytes for this decision)", maxNote))
		return
	}
	patch, err := json.Marshal(patchFields)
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
			AuthorType: "member", AuthorID: parseUUID(userID), DecisionID: decisionID, Content: content,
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

func (h *Handler) DismissIssueDecision(w http.ResponseWriter, r *http.Request) {
	if isMachineCredentialActor(r) {
		writeError(w, http.StatusForbidden, "only human members can dismiss decisions")
		return
	}
	r = h.withWakeupActor(r)
	var req struct {
		DecisionID string `json:"decision_id"`
		Reason     string `json:"reason"`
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
		writeError(w, http.StatusForbidden, "only the requested member can dismiss this decision")
		return
	}
	if req.DecisionID == "" || current.ID != req.DecisionID || current.State != "pending" {
		writeError(w, http.StatusConflict, "decision changed or is no longer pending; refresh before dismissing")
		return
	}
	decisionID, ok := parseUUIDOrBadRequest(w, req.DecisionID, "decision id")
	if !ok {
		return
	}
	req.Reason = strings.TrimSpace(req.Reason)
	if len(req.Reason) > 2000 {
		writeError(w, http.StatusBadRequest, "reason must not exceed 2000 bytes")
		return
	}
	patchFields := map[string]string{
		"decision.state": "dismissed", "decision.answer": "", "decision.note": req.Reason,
		"decision.responded_at": time.Now().UTC().Format(time.RFC3339Nano),
		"decision.closed_by":    "member:" + userID,
	}
	if maxReason := availableDecisionNoteBytes(parseIssueMetadata(issue.Metadata), patchFields); len(req.Reason) > maxReason {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("reason exceeds remaining issue metadata space (max %d bytes for this decision)", maxReason))
		return
	}
	patch, err := json.Marshal(patchFields)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to encode decision dismissal")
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
		content, err := decisionReceiptContent(metadata, "")
		if err != nil {
			return updated, err
		}
		receipt, err = q.InsertDecisionReceipt(r.Context(), db.InsertDecisionReceiptParams{
			ID: decisionID, IssueID: issue.ID, WorkspaceID: issue.WorkspaceID,
			AuthorType: "member", AuthorID: parseUUID(userID), DecisionID: decisionID, Content: content,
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
	h.publish(protocol.EventCommentCreated, uuidToString(issue.WorkspaceID), "member", userID, map[string]any{
		"comment": commentToResponse(receipt, nil, nil), "issue_title": issue.Title,
		"issue_assignee_type": textToPtr(issue.AssigneeType), "issue_assignee_id": uuidToPtr(issue.AssigneeID),
		"issue_status":   issue.Status,
		"issue_revision": updated.Revision,
	})
	writeJSON(w, http.StatusOK, decisionFromMetadata(uuidToString(issue.ID), "", issue.Title, metadata))
}

func (h *Handler) WithdrawIssueDecision(w http.ResponseWriter, r *http.Request) {
	r = h.withWakeupActor(r)
	var req struct {
		DecisionID      string `json:"decision_id"`
		Reason          string `json:"reason"`
		SourceCommentID string `json:"source_comment_id"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	req.Reason = strings.TrimSpace(req.Reason)
	if req.Reason == "" || len(req.Reason) > 2000 {
		writeError(w, http.StatusBadRequest, "reason is required (max 2000 bytes)")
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
	current := decisionFromMetadata(uuidToString(issue.ID), "", issue.Title, parseIssueMetadata(issue.Metadata))
	if current.ID == "" || current.State != "pending" || (req.DecisionID != "" && current.ID != req.DecisionID) {
		writeError(w, http.StatusConflict, "no matching pending decision to withdraw; refresh before retrying")
		return
	}
	decisionID, ok := parseUUIDOrBadRequest(w, current.ID, "decision id")
	if !ok {
		return
	}
	req.SourceCommentID = strings.TrimSpace(req.SourceCommentID)
	if req.SourceCommentID != "" {
		srcID, ok := parseUUIDOrBadRequest(w, req.SourceCommentID, "source_comment_id")
		if !ok {
			return
		}
		srcComment, err := h.Queries.GetCommentInWorkspace(r.Context(), db.GetCommentInWorkspaceParams{
			ID: srcID, WorkspaceID: issue.WorkspaceID,
		})
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				writeError(w, http.StatusBadRequest, "source_comment_id not found on this issue")
				return
			}
			slog.Warn("withdraw source comment lookup failed", append(logger.RequestAttrs(r), "error", err)...)
			writeError(w, http.StatusInternalServerError, "failed to validate source_comment_id")
			return
		}
		if srcComment.IssueID != issue.ID {
			writeError(w, http.StatusBadRequest, "source_comment_id does not belong to this issue")
			return
		}
	}
	fields := map[string]string{
		"decision.state": "withdrawn", "decision.answer": "", "decision.note": req.Reason,
		"decision.responded_at": time.Now().UTC().Format(time.RFC3339Nano),
		"decision.closed_by":    actorType + ":" + actorID,
	}
	if req.SourceCommentID != "" {
		fields["decision.source_comment_id"] = req.SourceCommentID
	}
	if maxReason := availableDecisionNoteBytes(parseIssueMetadata(issue.Metadata), fields); len(req.Reason) > maxReason {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("reason exceeds remaining issue metadata space (max %d bytes for this decision)", maxReason))
		return
	}
	patch, err := json.Marshal(fields)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to encode decision withdrawal")
		return
	}
	var receipt db.Comment
	updated, err := wakeupWrite(h, r, func(q *db.Queries) (db.Issue, error) {
		updated, err := q.CloseIssueDecision(r.Context(), db.CloseIssueDecisionParams{
			ID: issue.ID, WorkspaceID: issue.WorkspaceID, DecisionID: current.ID, Patch: patch,
		})
		if err != nil {
			return updated, err
		}
		metadata := parseIssueMetadata(updated.Metadata)
		content, err := decisionReceiptContent(metadata, "")
		if err != nil {
			return updated, err
		}
		receipt, err = q.InsertDecisionReceipt(r.Context(), db.InsertDecisionReceiptParams{
			ID: decisionID, IssueID: issue.ID, WorkspaceID: issue.WorkspaceID,
			AuthorType: actorType, AuthorID: parseUUID(actorID), DecisionID: decisionID, Content: content,
		})
		return updated, err
	})
	if err != nil {
		h.decisionWriteError(w, r, err)
		return
	}
	metadata := parseIssueMetadata(updated.Metadata)
	h.publish(protocol.EventIssueMetadataChanged, uuidToString(issue.WorkspaceID), actorType, actorID, map[string]any{
		"issue_id": uuidToString(issue.ID), "metadata": metadata, "issue_revision": updated.Revision,
	})
	h.publish(protocol.EventCommentCreated, uuidToString(issue.WorkspaceID), actorType, actorID, map[string]any{
		"comment": commentToResponse(receipt, nil, nil), "issue_title": issue.Title,
		"issue_assignee_type": textToPtr(issue.AssigneeType), "issue_assignee_id": uuidToPtr(issue.AssigneeID),
		"issue_status":   issue.Status,
		"issue_revision": updated.Revision,
	})
	writeJSON(w, http.StatusOK, decisionFromMetadata(uuidToString(issue.ID), "", issue.Title, metadata))
}

const decisionReceiptPrefix = service.DecisionReceiptPrefix

func decisionReceiptContent(metadata map[string]any, requestedBy string) (string, error) {
	return service.FormatDecisionReceipt(metadata, requestedBy)
}

func commentRowToComment(row db.CreateCommentRow) db.Comment {
	return db.Comment{
		ID:                 row.ID,
		IssueID:            row.IssueID,
		AuthorType:         row.AuthorType,
		AuthorID:           row.AuthorID,
		Content:            row.Content,
		Type:               row.Type,
		CreatedAt:          row.CreatedAt,
		UpdatedAt:          row.UpdatedAt,
		ParentID:           row.ParentID,
		WorkspaceID:        row.WorkspaceID,
		ResolvedAt:         row.ResolvedAt,
		ResolvedByType:     row.ResolvedByType,
		ResolvedByID:       row.ResolvedByID,
		SourceTaskID:       row.SourceTaskID,
		QuickActionID:      row.QuickActionID,
		ViaPluginID:        row.ViaPluginID,
		Revision:           row.Revision,
		RecoverySettledAt:  row.RecoverySettledAt,
		DeletedAt:          row.DeletedAt,
		SuppressedAgentIds: row.SuppressedAgentIds,
	}
}

func truncateBytesUTF8(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	ellipsis := "…"
	limit := maxBytes - len(ellipsis)
	if limit <= 0 {
		return ""
	}
	n := 0
	for i := range s {
		if i > limit {
			break
		}
		n = i
	}
	return s[:n] + ellipsis
}

func reviewerDispatchAccepted(outcomes []CommentTriggerOutcome, reviewerID string) bool {
	for _, outcome := range outcomes {
		if outcome.TargetType == "agent" && outcome.TargetID == reviewerID {
			return outcome.Status == DispatchQueued || outcome.Status == DispatchCoalesced || outcome.Status == DispatchDeferred
		}
	}
	return false
}

// RequestDecisionHelp lets the human decision owner pull in another active
// workspace agent to independently review a pending decision.
func (h *Handler) RequestDecisionHelp(w http.ResponseWriter, r *http.Request) {
	if isMachineCredentialActor(r) {
		writeError(w, http.StatusForbidden, "only human members can request decision review help")
		return
	}
	r = h.withWakeupActor(r)
	var req struct {
		DecisionID      string `json:"decision_id"`
		ReviewerAgentID string `json:"reviewer_agent_id"`
		Note            string `json:"note"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	req.Note = strings.TrimSpace(req.Note)
	if len(req.Note) > 1200 {
		writeError(w, http.StatusBadRequest, "note must not exceed 1200 bytes")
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
		writeError(w, http.StatusForbidden, "only the requested member can ask for help deciding")
		return
	}
	if req.DecisionID == "" || current.ID != req.DecisionID || current.State != "pending" {
		writeError(w, http.StatusConflict, "decision changed or is no longer pending; refresh before requesting review")
		return
	}
	if current.Kind == "form" {
		writeError(w, http.StatusBadRequest, "help me decide is not yet supported for multi-question form decisions")
		return
	}
	if current.ReviewState == "pending" {
		writeError(w, http.StatusConflict, "an agent review is already pending for this decision")
		return
	}
	reviewerUUID, ok := parseUUIDOrBadRequest(w, req.ReviewerAgentID, "reviewer_agent_id")
	if !ok {
		return
	}
	reviewerID := uuidToString(reviewerUUID)
	if current.RequestedBy == "agent:"+reviewerID {
		writeError(w, http.StatusBadRequest, "reviewer agent must be different from the requesting agent")
		return
	}
	agent, err := h.Queries.GetAgent(r.Context(), reviewerUUID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeError(w, http.StatusBadRequest, "reviewer agent not found in this workspace")
		} else {
			slog.Warn("decision reviewer agent lookup failed", append(logger.RequestAttrs(r), "error", err)...)
			writeError(w, http.StatusInternalServerError, "failed to validate reviewer agent")
		}
		return
	}
	if agent.WorkspaceID != issue.WorkspaceID || agent.ArchivedAt.Valid {
		writeError(w, http.StatusBadRequest, "reviewer agent must be an active agent in this workspace")
		return
	}
	reviewID := randomID()
	patch, err := json.Marshal(map[string]string{
		"decision.review_id":         reviewID,
		"decision.review_state":      "pending",
		"decision.reviewer_agent_id": reviewerID,
		"decision.reviewer_choice":   "",
		"decision.reviewer_note":     "",
		"decision.reviewed_at":       "",
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to encode decision review request")
		return
	}
	var reviewComment db.Comment
	updated, err := wakeupWrite(h, r, func(q *db.Queries) (db.StartIssueDecisionReviewRow, error) {
		updated, err := q.StartIssueDecisionReview(r.Context(), db.StartIssueDecisionReviewParams{
			ID: issue.ID, WorkspaceID: issue.WorkspaceID, OwnerID: userID, DecisionID: req.DecisionID, Patch: patch,
		})
		if err != nil {
			return updated, err
		}
		metadata := parseIssueMetadata(updated.Metadata)
		content := service.FormatDecisionHelpRequestComment(uuidToString(issue.ID), metadata, reviewerID, req.Note)
		row, err := q.CreateComment(r.Context(), db.CreateCommentParams{
			ID:          parseUUID(randomID()),
			IssueID:     issue.ID,
			WorkspaceID: issue.WorkspaceID,
			AuthorType:  "member",
			AuthorID:    parseUUID(userID),
			Content:     content,
			Type:        "system",
		})
		if err != nil {
			return updated, err
		}
		reviewComment = commentRowToComment(row)
		return updated, nil
	})
	if err != nil {
		h.decisionWriteError(w, r, err)
		return
	}
	metadata := parseIssueMetadata(updated.Metadata)
	revision := updated.Revision
	h.publish(protocol.EventIssueMetadataChanged, uuidToString(issue.WorkspaceID), "member", userID, map[string]any{
		"issue_id": uuidToString(issue.ID), "metadata": metadata, "issue_revision": revision,
	})
	h.publish(protocol.EventCommentCreated, uuidToString(issue.WorkspaceID), "member", userID, map[string]any{
		"comment": commentToResponse(reviewComment, nil, nil), "issue_title": issue.Title,
		"issue_assignee_type": textToPtr(issue.AssigneeType), "issue_assignee_id": uuidToPtr(issue.AssigneeID),
		"issue_status":   issue.Status,
		"issue_revision": revision,
	})
	dispatchCtx, cancelDispatch := context.WithTimeout(context.WithoutCancel(r.Context()), 15*time.Second)
	defer cancelDispatch()
	outcomes := h.triggerTasksForComment(dispatchCtx, issue, reviewComment, nil, "member", userID, userID, nil, nil)
	if !reviewerDispatchAccepted(outcomes, reviewerID) {
		failPatch, marshalErr := json.Marshal(map[string]string{
			"decision.review_state": "failed",
		})
		if marshalErr == nil {
			cleanupCtx, cancelCleanup := context.WithTimeout(context.WithoutCancel(r.Context()), 5*time.Second)
			defer cancelCleanup()
			failedRow, failErr := wakeupWrite(h, r.WithContext(cleanupCtx), func(q *db.Queries) (db.FailIssueDecisionReviewRow, error) {
				return q.FailIssueDecisionReview(cleanupCtx, db.FailIssueDecisionReviewParams{
					ID:          issue.ID,
					WorkspaceID: issue.WorkspaceID,
					DecisionID:  req.DecisionID,
					ReviewID:    reviewID,
					Patch:       failPatch,
				})
			})
			if failErr == nil {
				metadata = parseIssueMetadata(failedRow.Metadata)
				revision = failedRow.Revision
				h.publish(protocol.EventIssueMetadataChanged, uuidToString(issue.WorkspaceID), "member", userID, map[string]any{
					"issue_id": uuidToString(issue.ID), "metadata": metadata, "issue_revision": revision,
				})
			} else if !errors.Is(failErr, pgx.ErrNoRows) {
				slog.Warn("failed to mark blocked decision review as failed", append(logger.RequestAttrs(r), "error", failErr)...)
			}
		}
	}
	resp := decisionFromMetadata(uuidToString(issue.ID), "", issue.Title, metadata)
	resp.TriggerOutcomes = outcomes
	writeJSON(w, http.StatusOK, resp)
}

// SubmitDecisionReview records the designated reviewer agent's independent
// verdict. If it matches a distinct requesting agent's explicit recommendation,
// the decision auto-resolves by delegated consensus and resumes the requesting
// agent; otherwise it stays pending for the human owner with both positions visible.
func (h *Handler) SubmitDecisionReview(w http.ResponseWriter, r *http.Request) {
	r = h.withWakeupActor(r)
	var req struct {
		DecisionID string `json:"decision_id"`
		ReviewID   string `json:"review_id"`
		Choice     string `json:"choice"`
		Reasoning  string `json:"reasoning"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	req.DecisionID = strings.TrimSpace(req.DecisionID)
	req.ReviewID = strings.TrimSpace(req.ReviewID)
	req.Choice = strings.TrimSpace(req.Choice)
	req.Reasoning = strings.TrimSpace(req.Reasoning)
	if req.DecisionID == "" || req.ReviewID == "" {
		writeError(w, http.StatusBadRequest, "decision_id and review_id are required")
		return
	}
	if req.Reasoning == "" || len(req.Reasoning) > 2000 {
		writeError(w, http.StatusBadRequest, "reasoning is required (max 2000 bytes)")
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
	current := decisionFromMetadata(uuidToString(issue.ID), "", issue.Title, parseIssueMetadata(issue.Metadata))
	if current.ID == "" || current.ID != req.DecisionID || current.State != "pending" {
		writeError(w, http.StatusConflict, "no matching pending decision review; refresh before retrying")
		return
	}
	if current.Kind == "form" {
		writeError(w, http.StatusBadRequest, "decision review is not supported for multi-question form decisions")
		return
	}
	if current.ReviewState != "pending" || current.ReviewID != req.ReviewID {
		writeError(w, http.StatusConflict, "no matching pending decision review; refresh before retrying")
		return
	}
	if actorType != "agent" || actorID != current.ReviewerAgentID {
		writeError(w, http.StatusForbidden, "only the designated reviewer agent can submit this decision review")
		return
	}
	if _, err := validateDecisionAnswer(current, req.Choice, req.Reasoning, false); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	decisionID, ok := parseUUIDOrBadRequest(w, current.ID, "decision id")
	if !ok {
		return
	}
	distinctAgentRequester := strings.HasPrefix(current.RequestedBy, "agent:") && current.RequestedBy != "agent:"+actorID
	recommended := ""
	if distinctAgentRequester {
		recommended = protocol.ResolveRecommendedChoice(current.Kind, current.Options, current.RecommendedChoice, current.Recommendation)
	}
	agreed := distinctAgentRequester && recommended != "" && strings.EqualFold(recommended, req.Choice)
	now := time.Now().UTC().Format(time.RFC3339Nano)

	var fields map[string]string
	if agreed {
		consensusNote := truncateBytesUTF8("Agreed by requesting agent and reviewer agent: "+req.Reasoning, 2000)
		fields = map[string]string{
			"decision.state":           "answered",
			"decision.answer":          recommended,
			"decision.note":            consensusNote,
			"decision.responded_at":    now,
			"decision.closed_by":       "consensus:" + actorID,
			"decision.review_state":    "agreed",
			"decision.reviewer_choice": recommended,
			"decision.reviewer_note":   req.Reasoning,
			"decision.reviewed_at":     now,
		}
	} else {
		reviewState := "reviewed"
		if distinctAgentRequester && recommended != "" {
			reviewState = "disagreed"
		}
		fields = map[string]string{
			"decision.review_state":    reviewState,
			"decision.reviewer_choice": req.Choice,
			"decision.reviewer_note":   req.Reasoning,
			"decision.reviewed_at":     now,
		}
	}
	patch, err := json.Marshal(fields)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to encode decision review")
		return
	}
	var comment db.Comment
	updated, err := wakeupWrite(h, r, func(q *db.Queries) (db.Issue, error) {
		updated, err := q.CompleteIssueDecisionReview(r.Context(), db.CompleteIssueDecisionReviewParams{
			ID:              issue.ID,
			WorkspaceID:     issue.WorkspaceID,
			DecisionID:      req.DecisionID,
			ReviewerAgentID: actorID,
			ReviewID:        req.ReviewID,
			Patch:           patch,
		})
		if err != nil {
			return updated, err
		}
		metadata := parseIssueMetadata(updated.Metadata)
		if agreed {
			content, err := decisionReceiptContent(metadata, current.RequestedBy)
			if err != nil {
				return updated, err
			}
			comment, err = q.InsertDecisionReceipt(r.Context(), db.InsertDecisionReceiptParams{
				ID: decisionID, IssueID: issue.ID, WorkspaceID: issue.WorkspaceID,
				AuthorType: "agent", AuthorID: parseUUID(actorID), DecisionID: decisionID, Content: content,
			})
			return updated, err
		}
		content := service.FormatDecisionDisagreementComment(metadata, actorID)
		row, err := q.CreateComment(r.Context(), db.CreateCommentParams{
			ID:          parseUUID(randomID()),
			IssueID:     issue.ID,
			WorkspaceID: issue.WorkspaceID,
			AuthorType:  "agent",
			AuthorID:    parseUUID(actorID),
			Content:     content,
			Type:        "system",
			ParentID:    pgtype.UUID{},
		})
		if err != nil {
			return updated, err
		}
		comment = commentRowToComment(row)
		return updated, nil
	})
	if err != nil {
		h.decisionWriteError(w, r, err)
		return
	}
	metadata := parseIssueMetadata(updated.Metadata)
	h.publish(protocol.EventIssueMetadataChanged, uuidToString(issue.WorkspaceID), actorType, actorID, map[string]any{
		"issue_id": uuidToString(issue.ID), "metadata": metadata, "issue_revision": updated.Revision,
	})
	h.publish(protocol.EventCommentCreated, uuidToString(issue.WorkspaceID), actorType, actorID, map[string]any{
		"comment": commentToResponse(comment, nil, nil), "issue_title": issue.Title,
		"issue_assignee_type": textToPtr(issue.AssigneeType), "issue_assignee_id": uuidToPtr(issue.AssigneeID),
		"issue_status":   issue.Status,
		"issue_revision": updated.Revision,
	})
	resp := decisionFromMetadata(uuidToString(issue.ID), "", issue.Title, metadata)
	if agreed && strings.HasPrefix(current.RequestedBy, "agent:") {
		resp.TriggerOutcomes = h.triggerTasksForComment(r.Context(), issue, comment, nil, actorType, actorID, userID, nil, nil)
	}
	writeJSON(w, http.StatusOK, resp)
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

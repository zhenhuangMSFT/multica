package service

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

const DecisionReceiptPrefix = "<!--multica-decision:"

// FormatDecisionReceipt renders the immutable system comment that archives a
// terminal decision (answered, dismissed, or withdrawn). Only answered
// decisions carry an agent mention link to resume the requesting agent.
func FormatDecisionReceipt(metadata map[string]any, requestedBy string) (string, error) {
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
	text := func(key string) string {
		value, _ := metadata["decision."+key].(string)
		return value
	}
	// Quote user text so answers/reasons cannot introduce dispatching mention links.
	quote := func(raw string) string {
		raw = strings.ReplaceAll(raw, "mention://", "mention&#58;//")
		return "> " + strings.ReplaceAll(raw, "\n", "\n> ")
	}
	header := DecisionReceiptPrefix + strings.ReplaceAll(string(data), "mention://", `mention:\/\/`) + "-->\n\n"
	state := text("state")
	switch state {
	case "dismissed":
		content := header + "## Decision dismissed\n\n" + quote(text("question"))
		if note := text("note"); note != "" {
			content += "\n\n**Reason:**\n\n" + quote(note)
		}
		content += "\n\nDismissed by member `" + text("owner_id") + "` at " + text("responded_at") + "."
		return content, nil
	case "withdrawn":
		content := header + "## Decision withdrawn\n\n" + quote(text("question"))
		if note := text("note"); note != "" {
			content += "\n\n**Reason:**\n\n" + quote(note)
		}
		if sourceComment := text("source_comment_id"); sourceComment != "" {
			content += "\n\nSource comment: `" + sourceComment + "`."
		}
		actor := text("closed_by")
		if actor == "" {
			actor = "system"
		}
		content += "\n\nWithdrawn by `" + actor + "` at " + text("responded_at") + "."
		return content, nil
	default:
		answer := text("answer")
		if text("kind") == "go_nogo" {
			if answer == "go" {
				answer = "Go"
			} else {
				answer = "No-go"
			}
		}
		content := header + "## Decision answered\n\n" +
			quote(text("question")) + "\n\n**Answer:**\n\n" + quote(answer) +
			"\n\n**Note:**\n\n" + quote(text("note")) +
			"\n\nAnswered by member `" + text("owner_id") + "` at " + text("responded_at") + "."
		if strings.HasPrefix(requestedBy, "agent:") {
			agentID := strings.TrimPrefix(requestedBy, "agent:")
			if _, err := util.ParseUUID(agentID); err != nil {
				return "", err
			}
			content += "\n\n[Requesting agent](mention://agent/" + agentID + ") The requested decision is recorded above. Continue within the issue's existing authority; this is not blanket merge or deployment permission."
		}
		return content, nil
	}
}

// ClosePendingDecisionForClosedIssue automatically withdraws any remaining
// pending decision when an issue enters a terminal status (done or closed).
// Call it inside the same transaction as the status write so the status change,
// metadata update, and audit receipt commit atomically without dispatching an agent.
func ClosePendingDecisionForClosedIssue(ctx context.Context, q *db.Queries, issue db.Issue) (db.Issue, bool, error) {
	active, err := wakeupIssueActive(ctx, q, issue)
	if err != nil || active {
		return issue, false, err
	}
	if len(issue.Metadata) == 0 {
		return issue, false, nil
	}
	var metadata map[string]any
	if err := json.Unmarshal(issue.Metadata, &metadata); err != nil {
		return issue, false, nil
	}
	state, _ := metadata["decision.state"].(string)
	decisionID, _ := metadata["decision.id"].(string)
	if state != "pending" || decisionID == "" {
		return issue, false, nil
	}
	patch, err := json.Marshal(map[string]string{
		"decision.state":        "withdrawn",
		"decision.answer":       "",
		"decision.note":         "Issue moved to " + issue.Status,
		"decision.responded_at": time.Now().UTC().Format(time.RFC3339Nano),
		"decision.closed_by":    "system:issue_status",
	})
	if err != nil {
		return issue, false, err
	}
	updated, err := q.CloseIssueDecision(ctx, db.CloseIssueDecisionParams{
		ID:          issue.ID,
		WorkspaceID: issue.WorkspaceID,
		DecisionID:  decisionID,
		Patch:       patch,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return issue, false, nil
	}
	if err != nil {
		return db.Issue{}, false, err
	}
	var updatedMeta map[string]any
	if err := json.Unmarshal(updated.Metadata, &updatedMeta); err != nil {
		return updated, true, nil
	}
	if parsedID, err := util.ParseUUID(decisionID); err == nil {
		content, err := FormatDecisionReceipt(updatedMeta, "")
		if err != nil {
			return db.Issue{}, false, err
		}
		if _, err := q.InsertDecisionReceipt(ctx, db.InsertDecisionReceiptParams{
			ID:          parsedID,
			IssueID:     updated.ID,
			WorkspaceID: updated.WorkspaceID,
			AuthorType:  "system",
			AuthorID:    pgtype.UUID{Valid: true},
			DecisionID:  parsedID,
			Content:     content,
		}); err != nil {
			return db.Issue{}, false, err
		}
	}
	return updated, true, nil
}

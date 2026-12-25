package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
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
		switch text("kind") {
		case "go_nogo":
			if answer == "go" {
				answer = "Go"
			} else {
				answer = "No-go"
			}
		case "form":
			questions := protocol.ParseDecisionQuestions(text("questions"))
			var answers map[string]string
			if len(questions) > 0 && json.Unmarshal([]byte(answer), &answers) == nil {
				lines := make([]string, 0, len(questions))
				for idx, q := range questions {
					lines = append(lines, fmt.Sprintf("%d. **%s**: %s", idx+1, q.Title, answers[q.ID]))
				}
				answer = strings.Join(lines, "\n")
			}
		}
		attribution := "Answered by member `" + text("owner_id") + "` at " + text("responded_at") + "."
		if closedBy := text("closed_by"); strings.HasPrefix(closedBy, "consensus:") {
			reviewerID := strings.TrimPrefix(closedBy, "consensus:")
			attribution = "Answered by delegated agent consensus (owner `" + text("owner_id") + "`, reviewer agent `" + reviewerID + "`) at " + text("responded_at") + "."
		}
		content := header + "## Decision answered\n\n" +
			quote(text("question")) + "\n\n**Answer:**\n\n" + quote(answer) +
			"\n\n**Note:**\n\n" + quote(text("note")) +
			"\n\n" + attribution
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

func quoteDecisionText(raw string) string {
	raw = strings.ReplaceAll(raw, "mention://", "mention&#58;//")
	return "> " + strings.ReplaceAll(raw, "\n", "\n> ")
}

func formatDecisionChoiceValue(kind, value string) string {
	if kind == "go_nogo" {
		if value == "go" {
			return "Go"
		}
		if value == "no_go" {
			return "No-go"
		}
	}
	return value
}

func writeDecisionRecommendation(b *strings.Builder, kind, recommendedChoice, recommendation string) {
	choice := formatDecisionChoiceValue(kind, recommendedChoice)
	if choice == "" && recommendation == "" {
		return
	}
	b.WriteString("\n\n**Requesting agent's recommendation:**\n\n")
	if choice != "" {
		b.WriteString(quoteDecisionText(choice))
		if recommendation != "" && !strings.EqualFold(strings.TrimSpace(recommendation), choice) && !strings.EqualFold(strings.TrimSpace(recommendation), recommendedChoice) {
			b.WriteString("\n\n")
			b.WriteString(quoteDecisionText(recommendation))
		}
		return
	}
	b.WriteString(quoteDecisionText(recommendation))
}

// FormatDecisionHelpRequestComment renders the system comment that dispatches
// an independent reviewer agent when the decision owner clicks "Help me decide".
func FormatDecisionHelpRequestComment(issueID string, metadata map[string]any, reviewerAgentID, ownerNote string) string {
	text := func(key string) string {
		value, _ := metadata["decision."+key].(string)
		return value
	}
	var b strings.Builder
	b.WriteString("## Decision review requested\n\n")
	b.WriteString("[Reviewer agent](mention://agent/")
	b.WriteString(reviewerAgentID)
	b.WriteString(") The decision owner asked for an independent second opinion on this pending decision.\n\n")
	b.WriteString("**Question:**\n\n")
	b.WriteString(quoteDecisionText(text("question")))
	if kind := text("kind"); kind == "choice" && text("options") != "" {
		b.WriteString("\n\n**Options:**\n")
		for _, opt := range strings.Split(text("options"), "\n") {
			b.WriteString("\n- ")
			b.WriteString(strings.ReplaceAll(opt, "mention://", "mention&#58;//"))
		}
	}
	writeDecisionRecommendation(&b, text("kind"), text("recommended_choice"), text("recommendation"))
	if ownerNote != "" {
		b.WriteString("\n\n**Owner note:**\n\n")
		b.WriteString(quoteDecisionText(ownerNote))
	}
	b.WriteString("\n\nReview the issue context and submit your independent verdict with:\n\n```bash\nmultica issue decision review ")
	b.WriteString(issueID)
	b.WriteString(" --decision-id ")
	b.WriteString(text("id"))
	b.WriteString(" --review-id ")
	b.WriteString(text("review_id"))
	b.WriteString(" --choice \"<your-choice>\" --reasoning \"<concise-reasoning>\"\n```\n\n")
	b.WriteString("If your choice matches the requesting agent's explicit recommendation, the decision will auto-resolve and resume the requesting agent. If it differs, it will return to the owner with both positions to trade off.")
	return b.String()
}

// FormatDecisionDisagreementComment renders the system comment posted when the
// reviewer agent's choice differs from (or cannot be auto-matched to) the
// requesting agent's recommendation, pulling the owner back in for tradeoff.
func FormatDecisionDisagreementComment(metadata map[string]any, reviewerAgentID string) string {
	text := func(key string) string {
		value, _ := metadata["decision."+key].(string)
		return value
	}
	choice := formatDecisionChoiceValue(text("kind"), text("reviewer_choice"))
	var b strings.Builder
	if text("review_state") == "disagreed" {
		b.WriteString("## Decision review: agents disagreed\n\n")
	} else {
		b.WriteString("## Decision review completed\n\n")
	}
	b.WriteString(quoteDecisionText(text("question")))
	writeDecisionRecommendation(&b, text("kind"), text("recommended_choice"), text("recommendation"))
	b.WriteString("\n\n**Reviewer agent (`")
	b.WriteString(reviewerAgentID)
	b.WriteString("`) choice:**\n\n")
	b.WriteString(quoteDecisionText(choice))
	if note := text("reviewer_note"); note != "" {
		b.WriteString("\n\n**Reviewer reasoning:**\n\n")
		b.WriteString(quoteDecisionText(note))
	}
	b.WriteString("\n\n[Decision owner](mention://member/")
	b.WriteString(text("owner_id"))
	b.WriteString(") The decision remains pending for your final choice.")
	return b.String()
}

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"github.com/multica-ai/multica/server/internal/cli"
	"github.com/multica-ai/multica/server/pkg/protocol"
	"github.com/spf13/cobra"
)

var issueDecisionCmd = &cobra.Command{
	Use: "decision", Short: "Request or withdraw a decision on an issue",
}

var issueDecisionRequestCmd = &cobra.Command{
	Use: "request <issue-id>", Short: "Request go/no-go, input or a choice from a workspace member",
	Long: "Registers a decision on an existing issue. One request may be pending at a time; answered, dismissed, and withdrawn requests remain in history and the same issue can receive follow-ups. Agents must specify --owner with the member's user ID. Answers create an issue receipt and notify the requesting agent through normal dispatch, without changing issue status, merging or deploying.",
	Args: exactArgs(1), RunE: runIssueDecisionRequest,
}

var issueDecisionWithdrawCmd = &cobra.Command{
	Use: "withdraw <issue-id>", Short: "Withdraw a pending decision without fabricating an answer or dispatching an agent",
	Long: "Transitions an issue's pending decision to withdrawn, records an audit receipt on the issue, and does not dispatch any follow-up agent run. Use when an out-of-band thread reply already resolved the question.",
	Args: exactArgs(1), RunE: runIssueDecisionWithdraw,
}

var issueDecisionReviewCmd = &cobra.Command{
	Use: "review <issue-id>", Short: "Submit an independent second-opinion review for a pending decision",
	Long: "Submits the designated reviewer agent's independent choice and reasoning after the decision owner clicked Help me decide. If the choice agrees with the requesting agent's recommendation, the decision auto-resolves and resumes the requesting agent; otherwise it returns to the owner with both positions.",
	Args: exactArgs(1), RunE: runIssueDecisionReview,
}

func init() {
	issueDecisionRequestCmd.Flags().String("owner", "", "Decision owner's user ID (defaults to yourself for human callers)")
	issueDecisionRequestCmd.Flags().String("kind", "go_nogo", "Decision kind: go_nogo, input, choice, or form")
	issueDecisionRequestCmd.Flags().StringArray("option", nil, "Repeat for 2–10 distinct choices (single line, max 200 bytes each)")
	issueDecisionRequestCmd.Flags().String("questions-file", "", "Read 1–8 structured questions (JSON array) for kind=form from a UTF-8 file inside the current working directory")
	issueDecisionRequestCmd.Flags().String("question", "", "Decision question")
	issueDecisionRequestCmd.Flags().String("question-file", "", "Read the question from a UTF-8 file inside the current working directory")
	issueDecisionRequestCmd.Flags().String("context", "", "Short context summary (max 1200 bytes; defaults to the issue description excerpt)")
	issueDecisionRequestCmd.Flags().String("recommendation", "", "Recommended choice (max 1200 bytes)")
	issueDecisionRequestCmd.Flags().String("recommended-choice", "", "Optional structured recommended option (go/no_go or an exact choice option) for deterministic agent-review consensus")
	issueDecisionRequestCmd.Flags().String("consequences", "", "Consequences and scope limits (max 1200 bytes)")
	issueDecisionRequestCmd.Flags().String("output", "json", "Output format: json or table")
	issueDecisionWithdrawCmd.Flags().String("reason", "", "Reason for withdrawing the pending decision (required, max 2000 bytes)")
	issueDecisionWithdrawCmd.Flags().String("source-comment", "", "Optional comment ID that resolved the question out-of-band")
	issueDecisionWithdrawCmd.Flags().String("decision-id", "", "Optional specific pending decision ID to withdraw")
	issueDecisionWithdrawCmd.Flags().String("output", "json", "Output format: json or table")
	issueDecisionReviewCmd.Flags().String("choice", "", "Your independent choice (go/no_go, one of the listed options, or input text)")
	issueDecisionReviewCmd.Flags().String("reasoning", "", "Concise reasoning for your choice (required, max 2000 bytes)")
	issueDecisionReviewCmd.Flags().String("decision-id", "", "Pending decision ID to review (required)")
	issueDecisionReviewCmd.Flags().String("review-id", "", "Review attempt ID from the review request comment (required)")
	issueDecisionReviewCmd.Flags().String("output", "json", "Output format: json or table")
	issueDecisionCmd.AddCommand(issueDecisionRequestCmd)
	issueDecisionCmd.AddCommand(issueDecisionWithdrawCmd)
	issueDecisionCmd.AddCommand(issueDecisionReviewCmd)
	issueCmd.AddCommand(issueDecisionCmd)
}

func runIssueDecisionRequest(cmd *cobra.Command, args []string) error {
	question, _ := cmd.Flags().GetString("question")
	file, _ := cmd.Flags().GetString("question-file")
	kind, _ := cmd.Flags().GetString("kind")
	owner, _ := cmd.Flags().GetString("owner")
	summary, _ := cmd.Flags().GetString("context")
	recommendation, _ := cmd.Flags().GetString("recommendation")
	recommendedChoice, _ := cmd.Flags().GetString("recommended-choice")
	consequences, _ := cmd.Flags().GetString("consequences")
	for _, value := range []string{summary, recommendation, consequences} {
		if len(value) > 1200 {
			return fmt.Errorf("context, recommendation and consequences must not exceed 1200 bytes")
		}
	}
	if file != "" {
		if cmd.Flags().Changed("question") {
			return fmt.Errorf("use either --question or --question-file")
		}
		if err := ensureFileFlagWithinWorkdir(cmd, "question-file", "--question-file", file); err != nil {
			return err
		}
		content, err := os.ReadFile(file)
		if err != nil {
			return fmt.Errorf("read question file: %w", err)
		}
		question = strings.TrimPrefix(string(content), "\ufeff")
	}
	question = strings.TrimSpace(question)
	if question == "" || len(question) > 2000 {
		return fmt.Errorf("question is required and must not exceed 2000 bytes")
	}
	raw, err := cmd.Flags().GetStringArray("option")
	if err != nil {
		return err
	}
	options, err := protocol.NormalizeDecisionOptions(kind, raw)
	if err != nil {
		return err
	}
	questionsFile, _ := cmd.Flags().GetString("questions-file")
	var rawQuestions []protocol.DecisionQuestion
	if questionsFile != "" {
		if err := ensureFileFlagWithinWorkdir(cmd, "questions-file", "--questions-file", questionsFile); err != nil {
			return err
		}
		content, err := os.ReadFile(questionsFile)
		if err != nil {
			return fmt.Errorf("read questions file: %w", err)
		}
		trimmed := strings.TrimPrefix(string(content), "\ufeff")
		if err := json.Unmarshal([]byte(trimmed), &rawQuestions); err != nil {
			return fmt.Errorf("parse questions file: %w", err)
		}
	}
	questions, err := protocol.NormalizeDecisionQuestions(kind, rawQuestions)
	if err != nil {
		return err
	}
	normalizedRecChoice, err := protocol.NormalizeDecisionRecommendedChoice(kind, options, recommendedChoice)
	if err != nil {
		return err
	}
	client, err := newAPIClient(cmd)
	if err != nil {
		return err
	}
	ctx, cancel := cli.APIContext(context.Background())
	defer cancel()
	ref, err := resolveIssueRef(ctx, client, args[0])
	if err != nil {
		return fmt.Errorf("resolve issue: %w", err)
	}
	var result struct {
		ID        string                      `json:"id"`
		State     string                      `json:"state"`
		OwnerID   string                      `json:"owner_id"`
		Question  string                      `json:"question"`
		Options   []string                    `json:"options,omitempty"`
		Questions []protocol.DecisionQuestion `json:"questions,omitempty"`
	}
	body := map[string]any{
		"owner_id": owner, "kind": kind, "question": question,
		"context": summary, "recommendation": recommendation, "consequences": consequences,
	}
	if normalizedRecChoice != "" {
		body["recommended_choice"] = normalizedRecChoice
	}
	if len(options) > 0 {
		body["options"] = options
	}
	if len(questions) > 0 {
		body["questions"] = questions
	}
	if err := client.PostJSON(ctx, "/api/issues/"+ref.ID+"/decision", body, &result); err != nil {
		return fmt.Errorf("request decision: %w", err)
	}
	if result.ID == "" || result.State != "pending" || result.OwnerID == "" {
		return fmt.Errorf("decision request was sent but could not be verified; refresh the issue before retrying")
	}
	output, _ := cmd.Flags().GetString("output")
	if output == "json" {
		return cli.PrintJSON(os.Stdout, result)
	}
	fmt.Fprintf(os.Stdout, "Decision requested on %s for %s.\n", ref.ID, result.OwnerID)
	return nil
}

func runIssueDecisionWithdraw(cmd *cobra.Command, args []string) error {
	reason, _ := cmd.Flags().GetString("reason")
	sourceComment, _ := cmd.Flags().GetString("source-comment")
	decisionID, _ := cmd.Flags().GetString("decision-id")
	reason = strings.TrimSpace(reason)
	if reason == "" || len(reason) > 2000 {
		return fmt.Errorf("reason is required and must not exceed 2000 bytes")
	}
	client, err := newAPIClient(cmd)
	if err != nil {
		return err
	}
	ctx, cancel := cli.APIContext(context.Background())
	defer cancel()
	ref, err := resolveIssueRef(ctx, client, args[0])
	if err != nil {
		return fmt.Errorf("resolve issue: %w", err)
	}
	body := map[string]any{
		"reason": reason,
	}
	if strings.TrimSpace(sourceComment) != "" {
		body["source_comment_id"] = strings.TrimSpace(sourceComment)
	}
	if strings.TrimSpace(decisionID) != "" {
		body["decision_id"] = strings.TrimSpace(decisionID)
	}
	var result struct {
		ID              string `json:"id"`
		State           string `json:"state"`
		Note            string `json:"note"`
		ClosedBy        string `json:"closed_by,omitempty"`
		SourceCommentID string `json:"source_comment_id,omitempty"`
	}
	if err := client.PostJSON(ctx, "/api/issues/"+ref.ID+"/decision/withdraw", body, &result); err != nil {
		return fmt.Errorf("withdraw decision: %w", err)
	}
	if result.ID == "" || result.State != "withdrawn" {
		return fmt.Errorf("decision withdrawal was sent but could not be verified; refresh the issue before retrying")
	}
	output, _ := cmd.Flags().GetString("output")
	if output == "json" {
		return cli.PrintJSON(os.Stdout, result)
	}
	fmt.Fprintf(os.Stdout, "Decision %s withdrawn on %s.\n", result.ID, ref.ID)
	return nil
}

func runIssueDecisionReview(cmd *cobra.Command, args []string) error {
	choice, _ := cmd.Flags().GetString("choice")
	reasoning, _ := cmd.Flags().GetString("reasoning")
	decisionID, _ := cmd.Flags().GetString("decision-id")
	reviewID, _ := cmd.Flags().GetString("review-id")
	choice = strings.TrimSpace(choice)
	reasoning = strings.TrimSpace(reasoning)
	decisionID = strings.TrimSpace(decisionID)
	reviewID = strings.TrimSpace(reviewID)
	if decisionID == "" {
		return fmt.Errorf("decision-id is required")
	}
	if reviewID == "" {
		return fmt.Errorf("review-id is required")
	}
	if choice == "" || len(choice) > 2000 {
		return fmt.Errorf("choice is required and must not exceed 2000 bytes")
	}
	if reasoning == "" || len(reasoning) > 2000 {
		return fmt.Errorf("reasoning is required and must not exceed 2000 bytes")
	}
	client, err := newAPIClient(cmd)
	if err != nil {
		return err
	}
	ctx, cancel := cli.APIContext(context.Background())
	defer cancel()
	ref, err := resolveIssueRef(ctx, client, args[0])
	if err != nil {
		return fmt.Errorf("resolve issue: %w", err)
	}
	body := map[string]any{
		"decision_id": decisionID,
		"review_id":   reviewID,
		"choice":      choice,
		"reasoning":   reasoning,
	}
	var result struct {
		ID              string `json:"id"`
		State           string `json:"state"`
		ReviewID        string `json:"review_id,omitempty"`
		ReviewState     string `json:"review_state"`
		Answer          string `json:"answer,omitempty"`
		ReviewerChoice  string `json:"reviewer_choice,omitempty"`
		TriggerOutcomes []struct {
			TargetType string `json:"target_type"`
			TargetID   string `json:"target_id"`
			Status     string `json:"status"`
			ReasonCode string `json:"reason_code,omitempty"`
		} `json:"trigger_outcomes,omitempty"`
	}
	if err := client.PostJSON(ctx, "/api/issues/"+ref.ID+"/decision/review", body, &result); err != nil {
		return fmt.Errorf("submit decision review: %w", err)
	}
	if result.ID == "" || result.ReviewState == "" {
		return fmt.Errorf("decision review was sent but could not be verified; refresh the issue before retrying")
	}
	output, _ := cmd.Flags().GetString("output")
	if output == "json" {
		return cli.PrintJSON(os.Stdout, result)
	}
	if result.ReviewState == "agreed" && result.State == "answered" {
		fmt.Fprintf(os.Stdout, "Decision %s resolved by agent consensus on %s (%s).\n", result.ID, ref.ID, result.Answer)
		for _, outcome := range result.TriggerOutcomes {
			if outcome.Status != "queued" && outcome.Status != "coalesced" && outcome.Status != "deferred" {
				fmt.Fprintf(os.Stdout, "Warning: requesting agent continuation outcome is %s (%s).\n", outcome.Status, outcome.ReasonCode)
			}
		}
	} else {
		fmt.Fprintf(os.Stdout, "Decision %s review recorded (%s) on %s; awaiting owner tradeoff.\n", result.ID, result.ReviewState, ref.ID)
	}
	return nil
}

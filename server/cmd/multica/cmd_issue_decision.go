package main

import (
	"context"
	"fmt"
	"os"
	"strings"

	"github.com/multica-ai/multica/server/internal/cli"
	"github.com/spf13/cobra"
)

var issueDecisionCmd = &cobra.Command{
	Use: "decision", Short: "Request a member's decision on an issue",
}

var issueDecisionRequestCmd = &cobra.Command{
	Use: "request <issue-id>", Short: "Request go/no-go or input from a workspace member",
	Long: "Registers a decision on an existing issue. One request may be pending at a time; answered requests remain in history and the same issue can receive follow-ups. Agents must specify --owner with the member's user ID. Answers create an issue receipt and notify the requesting agent through normal dispatch, without changing issue status, merging or deploying.",
	Args: exactArgs(1), RunE: runIssueDecisionRequest,
}

func init() {
	issueDecisionRequestCmd.Flags().String("owner", "", "Decision owner's user ID (defaults to yourself for human callers)")
	issueDecisionRequestCmd.Flags().String("kind", "go_nogo", "Decision kind: go_nogo or input")
	issueDecisionRequestCmd.Flags().String("question", "", "Decision question")
	issueDecisionRequestCmd.Flags().String("question-file", "", "Read the question from a UTF-8 file inside the current working directory")
	issueDecisionRequestCmd.Flags().String("context", "", "Short context summary (max 1200 bytes; defaults to the issue description excerpt)")
	issueDecisionRequestCmd.Flags().String("recommendation", "", "Recommended choice (max 1200 bytes)")
	issueDecisionRequestCmd.Flags().String("consequences", "", "Consequences and scope limits (max 1200 bytes)")
	issueDecisionRequestCmd.Flags().String("output", "json", "Output format: json or table")
	issueDecisionCmd.AddCommand(issueDecisionRequestCmd)
	issueCmd.AddCommand(issueDecisionCmd)
}

func runIssueDecisionRequest(cmd *cobra.Command, args []string) error {
	question, _ := cmd.Flags().GetString("question")
	file, _ := cmd.Flags().GetString("question-file")
	kind, _ := cmd.Flags().GetString("kind")
	owner, _ := cmd.Flags().GetString("owner")
	summary, _ := cmd.Flags().GetString("context")
	recommendation, _ := cmd.Flags().GetString("recommendation")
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
	if kind != "go_nogo" && kind != "input" {
		return fmt.Errorf("--kind must be go_nogo or input")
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
		ID       string `json:"id"`
		State    string `json:"state"`
		OwnerID  string `json:"owner_id"`
		Question string `json:"question"`
	}
	if err := client.PostJSON(ctx, "/api/issues/"+ref.ID+"/decision", map[string]string{
		"owner_id": owner, "kind": kind, "question": question,
		"context": summary, "recommendation": recommendation, "consequences": consequences,
	}, &result); err != nil {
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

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
	Long: "Creates one decision per issue. Agents must specify --owner with the member's user ID. Answers are recorded on the Decisions page without changing issue status, merging or deploying. Existing issue wakeups may start runs.",
	Args: exactArgs(1), RunE: runIssueDecisionRequest,
}

func init() {
	issueDecisionRequestCmd.Flags().String("owner", "", "Decision owner's user ID (defaults to yourself for human callers)")
	issueDecisionRequestCmd.Flags().String("kind", "go_nogo", "Decision kind: go_nogo or input")
	issueDecisionRequestCmd.Flags().String("question", "", "Decision question")
	issueDecisionRequestCmd.Flags().String("question-file", "", "Read the question from a UTF-8 file inside the current working directory")
	issueDecisionRequestCmd.Flags().String("output", "json", "Output format: json or table")
	issueDecisionCmd.AddCommand(issueDecisionRequestCmd)
	issueCmd.AddCommand(issueDecisionCmd)
}

func runIssueDecisionRequest(cmd *cobra.Command, args []string) error {
	question, _ := cmd.Flags().GetString("question")
	file, _ := cmd.Flags().GetString("question-file")
	kind, _ := cmd.Flags().GetString("kind")
	owner, _ := cmd.Flags().GetString("owner")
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

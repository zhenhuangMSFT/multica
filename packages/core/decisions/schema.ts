import { z } from "zod";
import { CommentTriggerOutcomeSchema } from "../api/schemas";

export const DecisionQuestionOptionSchema = z.object({
  label: z.string().trim().min(1),
  description: z.string().default(""),
  recommended: z.boolean().default(false),
});

export const DecisionQuestionSchema = z.object({
  id: z.string().trim().min(1),
  title: z.string().trim().min(1),
  options: z.array(DecisionQuestionOptionSchema).min(2).max(8)
    .refine((opts) => new Set(opts.map((opt) => opt.label.toLowerCase())).size === opts.length),
});

export const DecisionSchema = z.object({
  id: z.string().min(1),
  issue_id: z.string().min(1),
  identifier: z.string(),
  title: z.string(),
  issue_status: z.string().default(""),
  owner_id: z.string().min(1),
  question: z.string().min(1),
  kind: z.enum(["go_nogo", "input", "choice", "form", "unknown"]).catch("unknown"),
  options: z.array(z.string().trim().min(1)).min(2).max(10)
    .refine((labels) => new Set(labels.map((label) => label.toLowerCase())).size === labels.length)
    .optional().catch(undefined),
  questions: z.array(DecisionQuestionSchema).min(1).max(8)
    .refine((qs) => new Set(qs.map((q) => q.id.toLowerCase())).size === qs.length)
    .optional().catch(undefined),
  state: z.enum(["pending", "answered", "dismissed", "withdrawn", "unknown"]).catch("unknown"),
  requested_at: z.string(),
  requested_by: z.string(),
  context: z.string().default(""),
  recommendation: z.string().default(""),
  recommended_choice: z.string().default(""),
  consequences: z.string().default(""),
  answer: z.string().default(""),
  note: z.string().default(""),
  responded_at: z.string().default(""),
  closed_by: z.string().default(""),
  source_comment_id: z.string().default(""),
  review_id: z.string().default(""),
  review_state: z.enum(["", "pending", "agreed", "disagreed", "reviewed", "failed"]).catch("").default(""),
  reviewer_agent_id: z.string().default(""),
  reviewer_choice: z.string().default(""),
  reviewer_note: z.string().default(""),
  reviewed_at: z.string().default(""),
  stale: z.boolean().default(false),
  stale_reason: z.string().default(""),
  stale_preview: z.string().default(""),
  stale_comment_at: z.string().default(""),
  trigger_outcomes: z.array(CommentTriggerOutcomeSchema).optional(),
});

export const DecisionPageSchema = z.object({
  items: z.array(DecisionSchema),
  next_cursor: z.string(),
});

export type DecisionQuestionOption = z.infer<typeof DecisionQuestionOptionSchema>;
export type DecisionQuestion = z.infer<typeof DecisionQuestionSchema>;
export type Decision = z.infer<typeof DecisionSchema>;
export type DecisionPage = z.infer<typeof DecisionPageSchema>;
export type DecisionState = "pending" | "history" | "answered" | "dismissed" | "withdrawn";
export type DecisionKind = "go_nogo" | "input" | "choice" | "form";

export interface RequestDecisionQuestionOption {
  label: string;
  description?: string;
  recommended?: boolean;
}

export interface RequestDecisionQuestion {
  id?: string;
  title: string;
  options: RequestDecisionQuestionOption[];
}

export interface RequestDecision {
  issueId: string;
  ownerId?: string;
  question: string;
  kind: DecisionKind;
  options?: string[];
  questions?: RequestDecisionQuestion[];
  context?: string;
  recommendation?: string;
  recommendedChoice?: string;
  consequences?: string;
}

export interface HelpDecideDecision {
  issueId: string;
  decisionId: string;
  reviewerAgentId: string;
  note?: string;
}

export interface AnswerDecision {
  issueId: string;
  decisionId: string;
  answer: string;
  writeIn?: boolean;
  note: string;
}

export interface DismissDecision {
  issueId: string;
  decisionId: string;
  reason?: string;
}

export interface WithdrawDecision {
  issueId: string;
  decisionId?: string;
  reason: string;
  sourceCommentId?: string;
}

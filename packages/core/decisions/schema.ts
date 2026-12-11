import { z } from "zod";

export const DecisionSchema = z.object({
  id: z.string().min(1),
  issue_id: z.string().min(1),
  identifier: z.string(),
  title: z.string(),
  owner_id: z.string().min(1),
  question: z.string().min(1),
  kind: z.enum(["go_nogo", "input", "unknown"]).catch("unknown"),
  state: z.enum(["pending", "answered", "unknown"]).catch("unknown"),
  requested_at: z.string(),
  requested_by: z.string(),
  answer: z.string().default(""),
  note: z.string().default(""),
  responded_at: z.string().default(""),
});

export const DecisionPageSchema = z.object({
  items: z.array(DecisionSchema),
  next_cursor: z.string(),
});

export type Decision = z.infer<typeof DecisionSchema>;
export type DecisionPage = z.infer<typeof DecisionPageSchema>;
export type DecisionState = "pending" | "answered";
export type DecisionKind = "go_nogo" | "input";

export interface RequestDecision {
  issueId: string;
  ownerId?: string;
  question: string;
  kind: DecisionKind;
}

export interface AnswerDecision {
  issueId: string;
  decisionId: string;
  answer: string;
  note: string;
}

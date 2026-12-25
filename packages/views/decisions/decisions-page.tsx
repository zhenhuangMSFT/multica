"use client";

import { useState } from "react";
import { useInfiniteQuery, useQuery } from "@tanstack/react-query";
import { useAuthStore } from "@multica/core/auth";
import { useWorkspaceId } from "@multica/core/hooks";
import { useWorkspacePaths } from "@multica/core/paths";
import { decisionListOptions, useAnswerDecision, useDismissDecision, useHelpDecideDecision, useRequestDecision } from "@multica/core/decisions/queries";
import { DecisionSchema, type Decision, type DecisionKind, type DecisionState } from "@multica/core/decisions/schema";
import { agentListOptions } from "@multica/core/workspace/queries";
import type { Agent, Issue } from "@multica/core/types";
import { Button } from "@multica/ui/components/ui/button";
import { Input } from "@multica/ui/components/ui/input";
import { Textarea } from "@multica/ui/components/ui/textarea";
import { AppLink } from "../navigation";
import { useT } from "../i18n";
import { PAGE_GUTTER, PageHeader } from "../layout/page-header";

function formatDecisionChoice(decision: Decision, value: string, goLabel: string, noGoLabel: string): string {
  if (decision.kind === "go_nogo") {
    if (value === "go") return goLabel;
    if (value === "no_go") return noGoLabel;
  }
  return value;
}

function parseFormAnswer(raw: string): Record<string, string> | null {
  if (!raw) return null;
  try {
    const parsed: unknown = JSON.parse(raw);
    if (!parsed || typeof parsed !== "object" || Array.isArray(parsed)) return null;
    const result: Record<string, string> = {};
    for (const [key, value] of Object.entries(parsed)) {
      if (typeof value === "string") result[key] = value;
    }
    return result;
  } catch {
    return null;
  }
}

function parseQuestionsMetadata(raw: unknown): unknown {
  if (typeof raw !== "string" || !raw.trim()) return undefined;
  try {
    return JSON.parse(raw);
  } catch {
    return undefined;
  }
}

function DecisionCard({ decision, agents = [], onResolved, inline = false }: { decision: Decision; agents?: Agent[]; onResolved: (decision: Decision) => void; inline?: boolean }) {
  const { t } = useT("inbox");
  const paths = useWorkspacePaths();
  const answerMutation = useAnswerDecision();
  const dismissMutation = useDismissDecision();
  const helpDecideMutation = useHelpDecideDecision();
  const [answer, setAnswer] = useState("");
  const [selectedOption, setSelectedOption] = useState<string | null>(() => {
    if (decision.kind === "choice" && decision.options && decision.recommended_choice && decision.options.includes(decision.recommended_choice)) {
      return decision.recommended_choice;
    }
    return null;
  });
  const [formAnswers, setFormAnswers] = useState<Record<string, string>>(() => {
    if (decision.kind !== "form" || !decision.questions) return {};
    const defaults: Record<string, string> = {};
    for (const q of decision.questions) {
      const rec = q.options.find((opt) => opt.recommended);
      if (rec) defaults[q.id] = rec.label;
    }
    return defaults;
  });
  const [note, setNote] = useState("");
  const [showHelpPicker, setShowHelpPicker] = useState(false);
  const [reviewerAgentId, setReviewerAgentId] = useState("");
  const [reviewerGuidance, setReviewerGuidance] = useState("");
  const [lastHelpResult, setLastHelpResult] = useState<Decision | null>(null);
  const pending = decision.state === "pending";
  const choices = decision.kind === "choice" ? decision.options : undefined;
  const formQuestions = decision.kind === "form" ? decision.questions : undefined;
  const writeIn = !!choices && selectedOption === "";
  const formComplete = !!formQuestions && formQuestions.every((q) => q.options.some((opt) => opt.label === formAnswers[q.id]));
  const response = formQuestions
    ? (formComplete ? JSON.stringify(formAnswers) : "")
    : choices && !writeIn
      ? selectedOption
      : answer.trim();
  const knownKind = decision.kind === "go_nogo" || decision.kind === "input" || !!choices || !!formQuestions;
  const busy = answerMutation.isPending || dismissMutation.isPending || helpDecideMutation.isPending;
  const activeError = answerMutation.error ?? dismissMutation.error ?? helpDecideMutation.error;
  const eligibleReviewers = agents.filter(
    (agent) => !agent.archived_at && decision.requested_by !== `agent:${agent.id}`,
  );
  const selectedReviewerId = reviewerAgentId || eligibleReviewers[0]?.id || "";
  const reviewerName = (id: string) => agents.find((agent) => agent.id === id)?.name || id;
  const goLabel = t(($) => $.decisions.go);
  const noGoLabel = t(($) => $.decisions.no_go);
  const recommendedChoiceLabel = decision.recommended_choice
    ? formatDecisionChoice(decision, decision.recommended_choice, goLabel, noGoLabel)
    : "";
  const showRecommendationRationale = !!decision.recommendation &&
    decision.recommendation.trim().toLowerCase() !== recommendedChoiceLabel.toLowerCase() &&
    decision.recommendation.trim().toLowerCase() !== decision.recommended_choice.toLowerCase();
  const hasRecommendation = !!recommendedChoiceLabel || !!decision.recommendation;

  const recentHelp = lastHelpResult && lastHelpResult.id === decision.id ? lastHelpResult : null;
  const liveHasOutcome = decision.review_state === "disagreed" || decision.review_state === "reviewed";
  const liveReviewPending = decision.review_state === "pending";
  const liveReviewFailed = decision.review_state === "failed";
  const recentHelpAccepted = !!recentHelp &&
    recentHelp.review_state === "pending" &&
    !!recentHelp.trigger_outcomes?.some(
      (outcome) => outcome.target_type === "agent" &&
        outcome.target_id === recentHelp.reviewer_agent_id &&
        ["queued", "coalesced", "deferred"].includes(outcome.status),
    );
  const recentHelpFailed = !!recentHelp && !liveHasOutcome && !liveReviewPending &&
    (recentHelp.review_state === "failed" || !recentHelpAccepted);
  const reviewPending = liveReviewPending || (!liveHasOutcome && !liveReviewFailed && recentHelpAccepted);
  const reviewFailed = liveReviewFailed || recentHelpFailed;
  const activeReviewerId = (liveReviewPending || liveReviewFailed || liveHasOutcome)
    ? decision.reviewer_agent_id
    : (recentHelp?.reviewer_agent_id || decision.reviewer_agent_id);
  const hasReviewOutcome = liveHasOutcome;

  function submit(value: string) {
    if (busy || !knownKind || !value || (choices && !writeIn && !choices.includes(value))) return;
    answerMutation.mutate({
      issueId: decision.issue_id, decisionId: decision.id, answer: value, note,
      ...(writeIn && { writeIn: true }),
    }, { onSuccess: onResolved });
  }

  function dismiss() {
    if (busy) return;
    dismissMutation.mutate({
      issueId: decision.issue_id, decisionId: decision.id, reason: note.trim(),
    }, { onSuccess: onResolved });
  }

  function requestHelp() {
    if (busy || !selectedReviewerId) return;
    helpDecideMutation.mutate({
      issueId: decision.issue_id,
      decisionId: decision.id,
      reviewerAgentId: selectedReviewerId,
      note: reviewerGuidance.trim(),
    }, {
      onSuccess: (updated) => {
        setLastHelpResult(updated);
        const accepted = updated.review_state === "pending" &&
          !!updated.trigger_outcomes?.some(
            (outcome) => outcome.target_type === "agent" &&
              outcome.target_id === updated.reviewer_agent_id &&
              ["queued", "coalesced", "deferred"].includes(outcome.status),
          );
        if (accepted) {
          setShowHelpPicker(false);
          setReviewerGuidance("");
        }
      },
    });
  }

  const staleDetail = decision.stale_reason === "owner_commented_and_issue_progressed"
    ? t(($) => $.decisions.stale_both)
    : decision.stale_reason === "issue_progressed"
      ? t(($) => $.decisions.stale_issue_progressed)
      : t(($) => $.decisions.stale_owner_commented);

  const historyBadge = decision.state === "dismissed"
    ? t(($) => $.decisions.dismissed)
    : decision.state === "withdrawn"
      ? t(($) => $.decisions.withdrawn)
      : decision.closed_by.startsWith("consensus:")
        ? t(($) => $.decisions.answered_consensus)
        : t(($) => $.decisions.answered);

  return (
    <article className="min-w-0 rounded-lg border p-4">
      {inline ? <p className="text-caption text-muted-foreground">{t(($) => $.decisions.scope)}</p> : <AppLink href={paths.issueDetail(decision.issue_id)} className="text-caption text-muted-foreground hover:underline">
        {decision.identifier} {decision.title}
      </AppLink>}
      <h2 className="mt-2 whitespace-pre-wrap break-words text-body font-medium">{decision.question}</h2>
      <div className="mt-2 space-y-2 whitespace-pre-wrap break-words text-caption text-muted-foreground">
        {decision.context && <p>{decision.context}</p>}
        {hasRecommendation && (
          <p>
            <strong>{t(($) => $.decisions.recommendation)}: </strong>
            {recommendedChoiceLabel}
            {recommendedChoiceLabel && showRecommendationRationale ? " — " : ""}
            {showRecommendationRationale || !recommendedChoiceLabel ? decision.recommendation : ""}
          </p>
        )}
        {decision.consequences && <p><strong>{t(($) => $.decisions.consequences)}: </strong>{decision.consequences}</p>}
        {!inline && <AppLink href={paths.issueDetail(decision.issue_id)} className="inline-block text-foreground underline">{t(($) => $.decisions.open_issue)}</AppLink>}
      </div>
      {pending && decision.stale && (
        <div role="note" data-stale="true" className="mt-3 space-y-1.5 rounded-md border border-amber-500/40 bg-amber-500/10 p-3 text-caption">
          <strong className="block font-medium text-foreground">{t(($) => $.decisions.stale_notice)}</strong>
          <p className="text-muted-foreground">{staleDetail}</p>
          {decision.stale_preview && (
            <blockquote className="border-l-2 border-amber-500/50 pl-2 whitespace-pre-wrap break-words text-foreground">
              {decision.stale_preview}
            </blockquote>
          )}
        </div>
      )}
      {pending && reviewPending && (
        <div role="status" data-review-state="pending" className="mt-3 rounded-md border border-blue-500/40 bg-blue-500/10 p-3 text-caption">
          <p className="font-medium text-foreground">
            {t(($) => $.decisions.help_decide_pending, { agent: reviewerName(activeReviewerId) })}
          </p>
        </div>
      )}
      {pending && reviewFailed && (
        <div role="alert" data-review-state="failed" className="mt-3 rounded-md border border-destructive/40 bg-destructive/10 p-3 text-caption text-destructive">
          <p className="font-medium">
            {t(($) => $.decisions.help_decide_blocked, { agent: reviewerName(activeReviewerId) })}
          </p>
        </div>
      )}
      {pending && hasReviewOutcome && (
        <div role="region" data-review-state={decision.review_state} className="mt-3 space-y-2 rounded-md border border-amber-500/40 bg-amber-500/10 p-3 text-caption">
          <strong className="block font-medium text-foreground">
            {decision.review_state === "disagreed"
              ? t(($) => $.decisions.help_decide_disagreed)
              : t(($) => $.decisions.help_decide_reviewed)}
          </strong>
          <div className="grid gap-2 sm:grid-cols-2">
            {hasRecommendation && (
              <div className="rounded border bg-background/80 p-2.5">
                <p className="font-medium text-foreground">{t(($) => $.decisions.recommendation)}</p>
                {recommendedChoiceLabel && (
                  <p className="mt-1 font-medium text-foreground">{recommendedChoiceLabel}</p>
                )}
                {(showRecommendationRationale || !recommendedChoiceLabel) && decision.recommendation && (
                  <p className="mt-1 whitespace-pre-wrap break-words text-muted-foreground">{decision.recommendation}</p>
                )}
              </div>
            )}
            <div className="rounded border bg-background/80 p-2.5">
              <p className="font-medium text-foreground">
                {t(($) => $.decisions.help_decide_reviewer_position, { agent: reviewerName(decision.reviewer_agent_id) })}
              </p>
              <p className="mt-1 font-medium text-foreground">
                {formatDecisionChoice(decision, decision.reviewer_choice, goLabel, noGoLabel)}
              </p>
              {decision.reviewer_note && (
                <p className="mt-1 whitespace-pre-wrap break-words text-muted-foreground">{decision.reviewer_note}</p>
              )}
            </div>
          </div>
        </div>
      )}
      {pending ? (
        <form className="mt-3 space-y-3" onSubmit={(event) => { event.preventDefault(); if (response) submit(response); }}>
          {choices && (
            <fieldset disabled={busy} className="min-w-0 space-y-2">
              <legend className="text-caption">{t(($) => $.decisions.choose_option)}</legend>
              {choices.map((option) => (
                <label key={option} className="flex cursor-pointer items-start gap-2 rounded-lg border p-3 text-body hover:bg-muted has-checked:border-primary has-checked:bg-primary/5 has-checked:hover:bg-primary/10">
                  <input type="radio" name={`choice-${decision.id}`} required value={option}
                    checked={selectedOption === option} onChange={() => setSelectedOption(option)} className="mt-1 shrink-0" />
                  <span className="min-w-0 flex-1 whitespace-pre-wrap break-words">
                    {option}
                    {decision.recommended_choice === option && (
                      <span className="ml-2 inline-block rounded bg-primary/10 px-1.5 py-0.5 text-caption font-medium text-primary">
                        {t(($) => $.decisions.recommended)}
                      </span>
                    )}
                  </span>
                </label>
              ))}
              <label className="flex cursor-pointer items-start gap-2 rounded-lg border p-3 text-body hover:bg-muted has-checked:border-primary has-checked:bg-primary/5 has-checked:hover:bg-primary/10">
                <input type="radio" name={`choice-${decision.id}`} required value=""
                  checked={writeIn} onChange={() => setSelectedOption("")} className="mt-1 shrink-0" />
                <span>{t(($) => $.decisions.write_in)}</span>
              </label>
            </fieldset>
          )}
          {formQuestions && (
            <div className="space-y-4">
              {formQuestions.map((q, index) => (
                <fieldset key={q.id} disabled={busy} className="min-w-0 space-y-2">
                  <legend className="text-body font-medium text-foreground">
                    {index + 1}. {q.title}
                  </legend>
                  <div className="space-y-2">
                    {q.options.map((opt) => {
                      const checked = formAnswers[q.id] === opt.label;
                      return (
                        <label
                          key={opt.label}
                          className="flex cursor-pointer items-start gap-2.5 rounded-lg border p-3 text-body transition-colors hover:bg-muted has-checked:border-primary has-checked:bg-primary/5 has-checked:hover:bg-primary/10"
                        >
                          <input
                            type="radio"
                            name={`form-${decision.id}-${q.id}`}
                            required
                            value={opt.label}
                            checked={checked}
                            onChange={() => setFormAnswers((prev) => ({ ...prev, [q.id]: opt.label }))}
                            className="mt-1 shrink-0"
                          />
                          <span className="min-w-0 flex-1 space-y-0.5">
                            <span className="block whitespace-pre-wrap break-words font-medium text-foreground">
                              {opt.label}
                              {opt.recommended && (
                                <span className="ml-2 inline-block rounded bg-primary/10 px-1.5 py-0.5 text-caption font-medium text-primary">
                                  {t(($) => $.decisions.recommended)}
                                </span>
                              )}
                            </span>
                            {opt.description && (
                              <span className="block whitespace-pre-wrap break-words text-caption text-muted-foreground">
                                {opt.description}
                              </span>
                            )}
                          </span>
                        </label>
                      );
                    })}
                  </div>
                </fieldset>
              ))}
            </div>
          )}
          {(decision.kind === "input" || writeIn) && (
            <label className="block space-y-1 text-caption">
              <span>{t(($) => writeIn ? $.decisions.your_answer : $.decisions.input)}</span>
              <Textarea value={answer} onChange={(event) => setAnswer(event.target.value)} disabled={busy} required maxLength={2000} />
            </label>
          )}
          {knownKind && (
            <label className="block space-y-1 text-caption">
              <span>{t(($) => formQuestions ? $.decisions.additional_notes : $.decisions.note)}</span>
              <Textarea value={note} onChange={(event) => setNote(event.target.value)} disabled={busy} maxLength={2000} />
            </label>
          )}
          <div className="flex flex-wrap gap-2" aria-busy={busy}>
            {decision.kind === "go_nogo" && (
              <>
                <Button type="button" disabled={busy} onClick={() => submit("go")}>{t(($) => $.decisions.go)}</Button>
                <Button type="button" variant="outline" disabled={busy} onClick={() => submit("no_go")}>{t(($) => $.decisions.no_go)}</Button>
              </>
            )}
            {(decision.kind === "input" || choices || formQuestions) && (
              <Button type="submit" disabled={busy || !response}>
                {formQuestions
                  ? t(($) => $.decisions.confirm_and_submit)
                  : choices
                    ? t(($) => $.decisions.submit_choice)
                    : t(($) => $.decisions.submit)}
              </Button>
            )}
            {knownKind && !formQuestions && !reviewPending && (
              <Button type="button" variant="outline" disabled={busy} onClick={() => setShowHelpPicker((open) => !open)}>
                {t(($) => $.decisions.help_decide)}
              </Button>
            )}
            {knownKind && (
              <Button type="button" variant="outline" disabled={busy} onClick={dismiss}>
                {t(($) => $.decisions.dismiss)}
              </Button>
            )}
          </div>
          {showHelpPicker && !reviewPending && (
            <div className="space-y-2 rounded-md border bg-muted/40 p-3 text-caption">
              <p className="text-muted-foreground">{t(($) => $.decisions.help_decide_desc)}</p>
              {eligibleReviewers.length === 0 ? (
                <p className="text-muted-foreground">{t(($) => $.decisions.help_decide_no_agents)}</p>
              ) : (
                <>
                  <label className="block space-y-1">
                    <span>{t(($) => $.decisions.help_decide_select_agent)}</span>
                    <select
                      className="w-full rounded-md border bg-background px-2.5 py-1.5 text-body"
                      value={selectedReviewerId}
                      disabled={busy}
                      onChange={(event) => setReviewerAgentId(event.target.value)}
                    >
                      {eligibleReviewers.map((agent) => (
                        <option key={agent.id} value={agent.id}>{agent.name}</option>
                      ))}
                    </select>
                  </label>
                  <label className="block space-y-1">
                    <span>{t(($) => $.decisions.help_decide_note)}</span>
                    <Textarea value={reviewerGuidance} onChange={(event) => setReviewerGuidance(event.target.value)} disabled={busy} maxLength={1200} />
                  </label>
                  <div className="flex flex-wrap gap-2">
                    <Button type="button" disabled={busy || !selectedReviewerId} onClick={requestHelp}>
                      {t(($) => $.decisions.help_decide_send)}
                    </Button>
                    <Button type="button" variant="ghost" disabled={busy} onClick={() => setShowHelpPicker(false)}>
                      {t(($) => $.decisions.help_decide_cancel)}
                    </Button>
                  </div>
                </>
              )}
            </div>
          )}
          {!knownKind && <p role="alert" className="text-caption text-destructive">{t(($) => $.decisions.unsupported)}</p>}
          {activeError && <p role="alert" className="break-words text-caption text-destructive">{activeError.message}</p>}
        </form>
      ) : (
        <div className="mt-3 space-y-2 whitespace-pre-wrap break-words text-body">
          <p className="text-caption font-medium text-muted-foreground">{historyBadge}</p>
          {decision.state === "answered" && (() => {
            const parsedAnswers = formQuestions ? parseFormAnswer(decision.answer) : null;
            if (formQuestions && parsedAnswers) {
              return (
                <ol className="space-y-1.5 text-body">
                  {formQuestions.map((q, index) => (
                    <li key={q.id}>
                      <span className="font-medium">{index + 1}. {q.title}:</span>{" "}
                      <span>{parsedAnswers[q.id] ?? ""}</span>
                    </li>
                  ))}
                </ol>
              );
            }
            return (
              <p>{decision.kind === "go_nogo" && decision.answer === "go" ? t(($) => $.decisions.go) : decision.kind === "go_nogo" && decision.answer === "no_go" ? t(($) => $.decisions.no_go) : decision.answer}</p>
            );
          })()}
          {decision.note && <p className="text-muted-foreground">{decision.note}</p>}
          {decision.responded_at && <p className="text-caption text-muted-foreground"><time dateTime={decision.responded_at}>{new Date(decision.responded_at).toLocaleString()}</time></p>}
        </div>
      )}
    </article>
  );
}

function AnswerReceipt({ decision, inline = false }: { decision: Decision; inline?: boolean }) {
  const { t } = useT("inbox");
  const paths = useWorkspacePaths();
  if (decision.state === "dismissed") {
    return (
      <div role="status" className="space-y-1 text-caption">
        <p>{t(($) => $.decisions.dismissed_receipt)}</p>
        {!inline && <AppLink href={paths.issueDetail(decision.issue_id)} className="underline">{t(($) => $.decisions.open_issue)}</AppLink>}
      </div>
    );
  }
  const requestedByAgent = decision.requested_by.startsWith("agent:");
  const accepted = !!decision.trigger_outcomes?.length &&
    decision.trigger_outcomes.every((outcome) => ["queued", "coalesced", "deferred"].includes(outcome.status));
  return (
    <div role={requestedByAgent && !accepted ? "alert" : "status"} className="space-y-1 text-caption">
      <p>{t(($) => $.decisions.saved)}</p>
      {requestedByAgent && <p>{accepted
        ? t(($) => $.decisions.continuation_queued) : t(($) => $.decisions.continuation_blocked)}</p>}
      {!inline && <AppLink href={paths.issueDetail(decision.issue_id)} className="underline">{t(($) => $.decisions.open_issue)}</AppLink>}
    </div>
  );
}

export function IssueDecision({ issue }: { issue: Pick<Issue, "id" | "identifier" | "title" | "metadata"> }) {
  const wsId = useWorkspaceId();
  const userId = useAuthStore((state) => state.user?.id);
  const { data: agents = [] } = useQuery(agentListOptions(wsId));
  const [receipt, setReceipt] = useState<Decision | null>(null);
  const metadata = issue.metadata;
  if (!userId || metadata?.["decision.owner_id"] !== userId) return null;
  if (receipt && receipt.state !== "pending" && receipt.owner_id === userId && receipt.issue_id === issue.id && receipt.id === metadata["decision.id"]) {
    return <AnswerReceipt decision={receipt} inline />;
  }
  if (metadata["decision.state"] !== "pending") return null;
  const options = metadata["decision.options"];
  const parsed = DecisionSchema.safeParse({
    issue_id: issue.id, identifier: issue.identifier, title: issue.title,
    id: metadata["decision.id"], owner_id: userId, state: "pending",
    question: metadata["decision.question"], kind: metadata["decision.kind"],
    options: typeof options === "string" ? options.split("\n") : undefined,
    questions: parseQuestionsMetadata(metadata["decision.questions"]),
    requested_at: metadata["decision.requested_at"], requested_by: metadata["decision.requested_by"],
    context: metadata["decision.context"], recommendation: metadata["decision.recommendation"],
    recommended_choice: metadata["decision.recommended_choice"],
    consequences: metadata["decision.consequences"],
    review_id: metadata["decision.review_id"],
    review_state: metadata["decision.review_state"],
    reviewer_agent_id: metadata["decision.reviewer_agent_id"],
    reviewer_choice: metadata["decision.reviewer_choice"],
    reviewer_note: metadata["decision.reviewer_note"],
    reviewed_at: metadata["decision.reviewed_at"],
  });
  return parsed.success
    ? <DecisionCard key={parsed.data.id} decision={parsed.data} agents={agents} onResolved={setReceipt} inline />
    : null;
}

function DecisionRequestForm() {
  const { t } = useT("inbox");
  const mutation = useRequestDecision();
  const [issueId, setIssueId] = useState("");
  const [question, setQuestion] = useState("");
  const [kind, setKind] = useState<DecisionKind>("go_nogo");
  return (
    <details className="rounded-lg border p-4">
      <summary className="cursor-pointer text-body font-medium">{t(($) => $.decisions.request)}</summary>
      <form className="mt-3 space-y-3" onSubmit={(event) => {
        event.preventDefault();
        if (mutation.isPending) return;
        mutation.mutate({ issueId: issueId.trim(), question: question.trim(), kind }, {
          onSuccess: () => { setIssueId(""); setQuestion(""); },
        });
      }}>
        <label className="block space-y-1 text-caption">
          <span>{t(($) => $.decisions.issue)}</span>
          <Input value={issueId} onChange={(event) => setIssueId(event.target.value)} required disabled={mutation.isPending} />
        </label>
        <label className="block space-y-1 text-caption">
          <span>{t(($) => $.decisions.question)}</span>
          <Textarea value={question} onChange={(event) => setQuestion(event.target.value)} required maxLength={2000} disabled={mutation.isPending} />
        </label>
        <div className="flex flex-wrap gap-2">
          <Button type="button" variant={kind === "go_nogo" ? "brand" : "outline"} aria-pressed={kind === "go_nogo"} disabled={mutation.isPending} onClick={() => setKind("go_nogo")}>{t(($) => $.decisions.go_nogo)}</Button>
          <Button type="button" variant={kind === "input" ? "brand" : "outline"} aria-pressed={kind === "input"} disabled={mutation.isPending} onClick={() => setKind("input")}>{t(($) => $.decisions.input)}</Button>
        </div>
        <p className="text-caption text-muted-foreground">{t(($) => $.decisions.request_help)}</p>
        <Button type="submit" disabled={mutation.isPending || !issueId.trim() || !question.trim()} aria-busy={mutation.isPending}>{t(($) => $.decisions.request)}</Button>
        {mutation.error && <p role="alert" className="break-words text-caption text-destructive">{mutation.error.message}</p>}
        {mutation.isSuccess && <p role="status" className="text-caption">{t(($) => $.decisions.requested)}</p>}
      </form>
    </details>
  );
}

export function DecisionsPage() {
  const { t } = useT("inbox");
  const wsId = useWorkspaceId();
  const userId = useAuthStore((state) => state.user?.id ?? "");
  const [state, setState] = useState<DecisionState>("pending");
  const scope = `${wsId}:${userId}`;
  const [answerReceipt, setAnswerReceipt] = useState<{ scope: string; decision: Decision } | null>(null);
  const lastAnswer = answerReceipt?.scope === scope ? answerReceipt.decision : null;
  const query = useInfiniteQuery(decisionListOptions(wsId, userId, state));
  const { data: agents = [] } = useQuery(agentListOptions(wsId));
  const items = query.data?.pages.flatMap((page) => page.items) ?? [];
  return (
    <div className="flex h-full min-h-0 flex-col">
      <PageHeader>
        <h1 className="flex-1 text-body font-medium">{t(($) => $.decisions.title)}</h1>
        <Button variant="ghost" size="sm" disabled={query.isFetching} onClick={() => { void query.refetch(); }}>{t(($) => $.decisions.refresh)}</Button>
      </PageHeader>
      <div className={`min-h-0 flex-1 overflow-y-auto py-4 ${PAGE_GUTTER}`}>
        <div className="mx-auto max-w-3xl space-y-4">
          <div className="flex flex-wrap gap-2">
            <Button variant={state === "pending" ? "brand" : "outline"} aria-pressed={state === "pending"} onClick={() => setState("pending")}>{t(($) => $.decisions.pending)}</Button>
            <Button variant={state === "history" ? "brand" : "outline"} aria-pressed={state === "history"} onClick={() => setState("history")}>{t(($) => $.decisions.history)}</Button>
          </div>
          <p className="text-caption text-muted-foreground">{t(($) => $.decisions.scope)}</p>
          <DecisionRequestForm />
          {lastAnswer && <AnswerReceipt decision={lastAnswer} />}
          {query.isLoading && <p role="status" className="text-body">{t(($) => $.decisions.loading)}</p>}
          {query.isError && (
            <div role="alert" className="space-y-2 text-body text-destructive">
              <p>{query.error.message}</p>
              <Button variant="outline" disabled={query.isFetching} onClick={() => { void query.refetch(); }}>{t(($) => $.decisions.retry)}</Button>
            </div>
          )}
          {!query.isLoading && !query.isError && items.length === 0 && <p className="text-body text-muted-foreground">{t(($) => state === "pending" ? $.decisions.empty : $.decisions.empty_history)}</p>}
          {items.map((decision) => <DecisionCard key={decision.id} decision={decision} agents={agents} onResolved={(resolved) => setAnswerReceipt({ scope, decision: resolved })} />)}
          {query.hasNextPage && <Button variant="outline" disabled={query.isFetchingNextPage} onClick={() => { void query.fetchNextPage(); }}>{t(($) => $.decisions.load_more)}</Button>}
        </div>
      </div>
    </div>
  );
}

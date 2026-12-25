// @vitest-environment node
import { afterEach, expect, it, vi } from "vitest";
import { ApiClient } from "./client";
import { countPendingDecisions } from "../decisions/queries";
import { DecisionSchema } from "../decisions/schema";

afterEach(() => vi.unstubAllGlobals());

const decision = {
  id: "decision-1", issue_id: "issue-1", identifier: "TEST-1", title: "Ship",
  owner_id: "member-1", question: "Proceed?", kind: "go_nogo", state: "pending",
  requested_at: "2026-12-11T00:00:00Z", requested_by: "agent:agent-1",
};

it("preserves pagination and safely disables future decision kinds", async () => {
  const fetchMock = vi.fn().mockResolvedValue(new Response(JSON.stringify({
    items: [{ ...decision, kind: "future" }], next_cursor: "50",
  })));
  vi.stubGlobal("fetch", fetchMock);
  const result = await new ApiClient("https://example.test").listDecisions("pending", "12");
  expect(fetchMock.mock.calls[0]?.[0]).toContain("/api/decisions?state=pending&after=12");
  expect(result.items[0]?.kind).toBe("unknown");
  expect(result.next_cursor).toBe("50");
});

it("preserves ordered choices and isolates malformed option lists", async () => {
  const choice = { ...decision, kind: "choice" };
  const options = ["Pilot, internal", "Wait"];
  const fetchMock = vi.fn()
    .mockResolvedValueOnce(new Response(JSON.stringify({ ...choice, options })))
    .mockResolvedValueOnce(new Response(JSON.stringify({
      items: [{ ...choice, options }, { ...choice, id: "bad", options: ["Wait", "Wait"] }], next_cursor: "",
    })));
  vi.stubGlobal("fetch", fetchMock);
  const client = new ApiClient("https://example.test");
  await client.requestDecision({ issueId: "TEST-1", question: "Which?", kind: "choice", options });
  expect(JSON.parse(fetchMock.mock.calls[0]?.[1]?.body).options).toEqual(options);
  const result = await client.listDecisions("pending");
  expect(result.items[0]?.options).toEqual(options);
  expect(result.items[1]?.options).toBeUndefined();
});

it("rejects malformed lists instead of claiming there are no decisions", async () => {
  vi.stubGlobal("fetch", vi.fn().mockResolvedValue(new Response(JSON.stringify({ items: "invalid" }))));
  await expect(new ApiClient("https://example.test").listDecisions("pending")).rejects.toThrow("Invalid decision list");
});

it("sends the decision identity and input without changing issue status", async () => {
  const fetchMock = vi.fn().mockResolvedValue(new Response(JSON.stringify({ ...decision, state: "answered", answer: "go" })));
  vi.stubGlobal("fetch", fetchMock);
  await new ApiClient("https://example.test").answerDecision({ issueId: "issue-1", decisionId: "decision-1", answer: "go", note: "Only staging" });
  expect(JSON.parse(fetchMock.mock.calls[0]?.[1]?.body)).toEqual({
    decision_id: "decision-1", answer: "go", note: "Only staging",
  });
});

it("marks an explicit choice write-in on the wire", async () => {
  const fetchMock = vi.fn().mockResolvedValue(new Response(JSON.stringify({
    ...decision, kind: "choice", options: ["A", "B"], state: "answered", answer: "C",
  })));
  vi.stubGlobal("fetch", fetchMock);
  await new ApiClient("https://example.test").answerDecision({
    issueId: "issue-1", decisionId: "decision-1", answer: "C", writeIn: true, note: "",
  });
  expect(JSON.parse(fetchMock.mock.calls[0]?.[1]?.body)).toMatchObject({ answer: "C", write_in: true });
});

it("surfaces unverified writes rather than replaying them", async () => {
  const fetchMock = vi.fn().mockResolvedValue(new Response("{}"));
  vi.stubGlobal("fetch", fetchMock);
  await expect(new ApiClient("https://example.test").requestDecision({
    issueId: "TEST-1", question: "Proceed?", kind: "go_nogo",
  })).rejects.toThrow("Refresh before retrying");
  expect(fetchMock).toHaveBeenCalledTimes(1);
});

it("preserves request context and a blocked continuation outcome", async () => {
  const fetchMock = vi.fn().mockResolvedValue(new Response(JSON.stringify({
    ...decision, context: "Internal pilot", recommendation: "Go", consequences: "Staging only",
    trigger_outcomes: [{ target_type: "agent", target_id: "requester", status: "blocked", reason_code: "runtime_offline" }],
  })));
  vi.stubGlobal("fetch", fetchMock);
  const result = await new ApiClient("https://example.test").requestDecision({
    issueId: "TEST-1", question: "Proceed?", kind: "go_nogo", context: "Internal pilot",
    recommendation: "Go", consequences: "Staging only",
  });
  expect(JSON.parse(fetchMock.mock.calls[0]?.[1]?.body)).toMatchObject({ context: "Internal pilot", recommendation: "Go", consequences: "Staging only" });
  expect(result.trigger_outcomes?.[0]?.status).toBe("blocked");
});

it("dismisses and withdraws decisions and parses history and stale fields", async () => {
  const fetchMock = vi.fn()
    .mockResolvedValueOnce(new Response(JSON.stringify({ ...decision, state: "dismissed", note: "Already handled in thread", closed_by: "member:member-1" })))
    .mockResolvedValueOnce(new Response(JSON.stringify({ ...decision, state: "withdrawn", note: "Resolved in comment", source_comment_id: "comment-1" })))
    .mockResolvedValueOnce(new Response(JSON.stringify({
      items: [{ ...decision, stale: true, stale_reason: "owner_commented", stale_preview: "Go ahead with option B" }],
      next_cursor: "",
    })));
  vi.stubGlobal("fetch", fetchMock);
  const client = new ApiClient("https://example.test");
  const dismissed = await client.dismissDecision({ issueId: "issue-1", decisionId: "decision-1", reason: "Already handled in thread" });
  expect(dismissed.state).toBe("dismissed");
  expect(fetchMock.mock.calls[0]?.[0]).toContain("/api/issues/issue-1/decision/dismiss");
  const withdrawn = await client.withdrawDecision({ issueId: "issue-1", decisionId: "decision-1", reason: "Resolved in comment", sourceCommentId: "comment-1" });
  expect(withdrawn.state).toBe("withdrawn");
  expect(withdrawn.source_comment_id).toBe("comment-1");
  expect(fetchMock.mock.calls[1]?.[0]).toContain("/api/issues/issue-1/decision/withdraw");
  const pending = await client.listDecisions("pending");
  expect(pending.items[0]?.stale).toBe(true);
  expect(pending.items[0]?.stale_preview).toBe("Go ahead with option B");
});

it("counts unique pending decisions across pages and tracks pagination overflow", () => {
  expect(countPendingDecisions(undefined)).toEqual({ count: 0, hasMore: false });
  const itemA = DecisionSchema.parse({ ...decision, id: "decision-a" });
  const itemB = DecisionSchema.parse({ ...decision, id: "decision-b" });
  expect(
    countPendingDecisions({
      pageParams: ["", "1:decision-a"],
      pages: [
        { items: [itemA], next_cursor: "1:decision-a" },
        { items: [itemA, itemB], next_cursor: "2:decision-b" },
      ],
    }),
  ).toEqual({ count: 2, hasMore: true });
  expect(
    countPendingDecisions({
      pageParams: [""],
      pages: [{ items: [itemA, itemB], next_cursor: "" }],
    }),
  ).toEqual({ count: 2, hasMore: false });
});

it("requests help deciding and parses review consensus and disagreement fields", async () => {
  const fetchMock = vi.fn().mockResolvedValue(new Response(JSON.stringify({
    ...decision,
    recommended_choice: "go",
    review_state: "pending",
    reviewer_agent_id: "agent-2",
    trigger_outcomes: [{ target_type: "agent", target_id: "agent-2", status: "queued" }],
  })));
  vi.stubGlobal("fetch", fetchMock);
  const client = new ApiClient("https://example.test");
  const result = await client.helpDecideDecision({
    issueId: "issue-1",
    decisionId: "decision-1",
    reviewerAgentId: "agent-2",
    note: "Focus on rollback safety",
  });
  expect(fetchMock.mock.calls[0]?.[0]).toContain("/api/issues/issue-1/decision/help-decide");
  expect(JSON.parse(fetchMock.mock.calls[0]?.[1]?.body)).toEqual({
    decision_id: "decision-1",
    reviewer_agent_id: "agent-2",
    note: "Focus on rollback safety",
  });
  expect(result.review_state).toBe("pending");
  expect(result.reviewer_agent_id).toBe("agent-2");
  expect(result.recommended_choice).toBe("go");
});

it("sends multi-question form decisions and isolates malformed question arrays", async () => {
  const minimalQuestions = [
    {
      title: "Rollout channel",
      options: [{ label: "Canary" }, { label: "All users" }],
    },
  ];
  const questions = [
    {
      id: "relay",
      title: "Escalation policy",
      options: [
        { label: "Auto-advance after 4h", description: "Up to 3 rounds", recommended: true },
        { label: "Manual", description: "Single ping", recommended: false },
      ],
    },
  ];
  const fetchMock = vi.fn()
    .mockResolvedValueOnce(new Response(JSON.stringify({ ...decision, kind: "form", questions })))
    .mockResolvedValueOnce(new Response(JSON.stringify({
      items: [
        { ...decision, kind: "form", questions },
        { ...decision, id: "bad-form", kind: "form", questions: [{ id: "q1", title: "Bad", options: [{ label: "Only one" }] }] },
      ],
      next_cursor: "",
    })));
  vi.stubGlobal("fetch", fetchMock);
  const client = new ApiClient("https://example.test");
  await client.requestDecision({ issueId: "TEST-1", question: "Approve defaults", kind: "form", questions: minimalQuestions });
  expect(JSON.parse(fetchMock.mock.calls[0]?.[1]?.body).questions).toEqual(minimalQuestions);
  const list = await client.listDecisions("pending");
  expect(list.items[0]?.questions).toEqual(questions);
  expect(list.items[1]?.questions).toBeUndefined();
});

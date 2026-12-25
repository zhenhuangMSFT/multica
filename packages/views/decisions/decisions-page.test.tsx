import type { ReactNode } from "react";
import { act, cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { api } from "@multica/core/api";
import { useWorkspaceId } from "@multica/core/hooks";
import type { Decision } from "@multica/core/decisions/schema";
import { DecisionsPage, IssueDecision } from "./decisions-page";
import inbox from "../locales/en/inbox.json";

vi.mock("@multica/core/api", () => ({
  api: {
    listDecisions: vi.fn(),
    answerDecision: vi.fn(),
    dismissDecision: vi.fn(),
    requestDecision: vi.fn(),
    helpDecideDecision: vi.fn(),
    listAgents: vi.fn(async () => []),
  },
}));
vi.mock("@multica/core/hooks", () => ({ useWorkspaceId: vi.fn(() => "workspace-1") }));
vi.mock("@multica/core/auth", () => ({
  useAuthStore: (selector: (state: { user: { id: string } }) => unknown) => selector({ user: { id: "member-1" } }),
}));
vi.mock("@multica/core/paths", () => ({ useWorkspacePaths: () => ({ issueDetail: (id: string) => `/acme/issues/${id}` }) }));
vi.mock("../navigation", () => ({
  AppLink: ({ children, href }: { children: ReactNode; href: string }) => <a href={href}>{children}</a>,
}));
vi.mock("../layout/page-header", () => ({
  PAGE_GUTTER: "px-4", PageHeader: ({ children }: { children: ReactNode }) => <header>{children}</header>,
}));
vi.mock("../i18n", () => ({
  useT: () => ({
    t: (selector: (resources: typeof inbox) => string, vars?: Record<string, string>) => {
      let text = selector(inbox);
      if (vars) {
        for (const [k, v] of Object.entries(vars)) {
          text = text.replace(`{{${k}}}`, v);
        }
      }
      return text;
    },
  }),
}));

const decision: Decision = {
  id: "decision-1", issue_id: "issue-1", identifier: "TEST-1", title: "Ship", issue_status: "blocked",
  owner_id: "member-1", question: "Proceed to staging?", kind: "go_nogo",
  state: "pending", requested_at: "", requested_by: "agent:agent-1",
  answer: "", note: "", responded_at: "",
  closed_by: "", source_comment_id: "",
  recommended_choice: "",
  review_id: "", review_state: "", reviewer_agent_id: "", reviewer_choice: "", reviewer_note: "", reviewed_at: "",
  stale: false, stale_reason: "", stale_preview: "", stale_comment_at: "",
  context: "", recommendation: "", consequences: "",
};

const clients: QueryClient[] = [];
function renderPage() {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } });
  clients.push(qc);
  return render(<QueryClientProvider client={qc}><DecisionsPage /></QueryClientProvider>);
}
afterEach(() => { cleanup(); clients.splice(0).forEach((qc) => qc.clear()); vi.restoreAllMocks(); vi.mocked(useWorkspaceId).mockReturnValue("workspace-1"); });

it("lets only the requested member explicitly answer from issue metadata without a queue entry", async () => {
  const qc = new QueryClient();
  clients.push(qc);
  const write = vi.spyOn(api, "answerDecision").mockClear().mockResolvedValue({
    ...decision, kind: "choice", state: "answered", answer: "Partners",
  });
  const show = (owner: string, id: string) => (
    <QueryClientProvider client={qc}>
      <IssueDecision issue={{
        id: decision.issue_id, identifier: decision.identifier, title: decision.title,
        metadata: {
          "decision.id": id, "decision.owner_id": owner, "decision.state": "pending",
          "decision.question": decision.question, "decision.kind": "choice",
          "decision.options": "Internal\nPartners", "decision.requested_at": decision.requested_at,
          "decision.requested_by": decision.requested_by,
        },
      }} />
    </QueryClientProvider>
  );
  const { rerender } = render(show("other", decision.id));
  expect(screen.queryByRole("radio")).toBeNull();
  rerender(show(decision.owner_id, decision.id));
  fireEvent.click(screen.getByLabelText("Partners"));
  expect(write).not.toHaveBeenCalled();
  fireEvent.click(screen.getByRole("button", { name: inbox.decisions.submit_choice }));
  await screen.findByText(inbox.decisions.saved);
  expect(write).toHaveBeenCalledWith({ issueId: decision.issue_id, decisionId: decision.id, answer: "Partners", note: "" });
  expect(screen.queryByRole("radio")).toBeNull();
  rerender(show(decision.owner_id, "next"));
  expect(screen.getByLabelText("Partners")).not.toBeChecked();
});

it.each(["go", "no_go"])("records %s with optional context and keeps failures retryable", async (answer) => {
  vi.spyOn(api, "listDecisions").mockResolvedValue({ items: [decision], next_cursor: "" });
  const write = vi.spyOn(api, "answerDecision").mockRejectedValue(new Error("Save failed"));
  renderPage();
  const card = (await screen.findByText(decision.question)).closest("article")!;
  fireEvent.change(within(card).getByLabelText("Note (optional)"), { target: { value: "Staging only" } });
  fireEvent.click(within(card).getByRole("button", { name: answer === "go" ? "Go" : "No-go" }));
  await screen.findByText("Save failed");
  expect(write).toHaveBeenCalledWith({ issueId: "issue-1", decisionId: "decision-1", answer, note: "Staging only" });
  expect(within(card).getByLabelText("Note (optional)")).toHaveValue("Staging only");
  expect(within(card).getByRole("button", { name: answer === "go" ? "Go" : "No-go" })).toBeEnabled();
  expect(screen.getByRole("link", { name: "TEST-1 Ship" })).toHaveAttribute("href", "/acme/issues/issue-1");
});

it("shows decision context and preserves a blocked continuation receipt after the card leaves pending", async () => {
  let answered = false;
  vi.spyOn(api, "listDecisions").mockImplementation(async () => ({ items: answered ? [] : [{
    ...decision, context: "Internal pilot only.", recommendation: "Go to staging.", consequences: "No production deployment.",
  }], next_cursor: "" }));
  vi.spyOn(api, "answerDecision").mockImplementation(async () => {
    answered = true;
    return { ...decision, state: "answered", answer: "go", trigger_outcomes: [
      { target_type: "agent", target_id: "agent-1", status: "blocked", reason_code: "runtime_offline" },
    ] };
  });
  renderPage();
  await screen.findByText("Internal pilot only.");
  expect(screen.getByText("Go to staging.")).toBeInTheDocument();
  expect(screen.getByText("No production deployment.")).toBeInTheDocument();
  fireEvent.click(screen.getByRole("button", { name: /^Go$/ }));
  await screen.findByText("Decision saved with a receipt on the issue.");
  await screen.findByText(/agent continuation was not confirmed/);
  await waitFor(() => expect(screen.queryByRole("button", { name: /^Go$/ })).not.toBeInTheDocument());
  expect(screen.getByRole("link", { name: "Open issue" })).toHaveAttribute("href", "/acme/issues/issue-1");
});

it("requires an explicit choice and sends only the final selection with the note", async () => {
  const choice = { ...decision, kind: "choice", options: ["Internal", "Partners", "Everyone"], recommendation: "Internal" } satisfies Decision;
  vi.spyOn(api, "listDecisions").mockResolvedValue({ items: [choice], next_cursor: "" });
  const write = vi.spyOn(api, "answerDecision").mockClear().mockResolvedValue({ ...choice, state: "answered", answer: "Partners" });
  renderPage();
  const group = await screen.findByRole("group", { name: "Choose one option" });
  const submit = screen.getByRole("button", { name: "Submit choice" });
  expect(submit).toBeDisabled();
  const first = within(group).getByRole("radio", { name: "Internal" });
  expect(first).not.toBeChecked();
  fireEvent.click(first);
  fireEvent.click(within(group).getByRole("radio", { name: inbox.decisions.write_in }));
  fireEvent.change(screen.getByLabelText("Your answer"), { target: { value: "Draft" } });
  fireEvent.click(within(group).getByRole("radio", { name: "Partners" }));
  expect(screen.queryByLabelText("Your answer")).toBeNull();
  expect(first).not.toBeChecked();
  expect(write).not.toHaveBeenCalled();
  fireEvent.change(screen.getByLabelText("Note (optional)"), { target: { value: "Pilot only" } });
  fireEvent.click(submit);
  await screen.findByText("Decision saved with a receipt on the issue.");
  expect(write).toHaveBeenCalledWith({ issueId: "issue-1", decisionId: "decision-1", answer: "Partners", note: "Pilot only" });
});

it("requires a nonblank write-in and submits it separately from the note", async () => {
  const choice = { ...decision, kind: "choice", options: ["Internal", "Partners"] } satisfies Decision;
  vi.spyOn(api, "listDecisions").mockResolvedValue({ items: [choice], next_cursor: "" });
  const write = vi.spyOn(api, "answerDecision").mockClear().mockResolvedValue({ ...choice, state: "answered", answer: "Pilot group" });
  renderPage();
  fireEvent.click(await screen.findByRole("radio", { name: "Internal" }));
  fireEvent.click(screen.getByRole("radio", { name: inbox.decisions.write_in }));
  const submit = screen.getByRole("button", { name: "Submit choice" });
  const input = screen.getByLabelText("Your answer");
  fireEvent.change(input, { target: { value: "   " } });
  expect(submit).toBeDisabled();
  fireEvent.change(input, { target: { value: "  Pilot group  " } });
  fireEvent.change(screen.getByLabelText("Note (optional)"), { target: { value: "This week" } });
  fireEvent.click(submit);
  await screen.findByText(inbox.decisions.saved);
  expect(write).toHaveBeenCalledWith({
    issueId: decision.issue_id, decisionId: decision.id, answer: "Pilot group", writeIn: true, note: "This week",
  });
});

it("requires input and disables actions while the response is pending", async () => {
  vi.spyOn(api, "listDecisions").mockResolvedValue({ items: [{ ...decision, kind: "input" }], next_cursor: "" });
  let resolve!: (value: Decision) => void;
  const write = vi.spyOn(api, "answerDecision").mockImplementation(() => new Promise((yes) => { resolve = yes; }));
  renderPage();
  const card = (await screen.findByText(decision.question)).closest("article")!;
  const submit = within(card).getByRole("button", { name: "Submit input" });
  expect(submit).toBeDisabled();
  fireEvent.change(within(card).getByLabelText("Input"), { target: { value: "  Use option B  " } });
  fireEvent.click(submit);
  await waitFor(() => expect(submit).toBeDisabled());
  expect(write).toHaveBeenCalledWith({ issueId: "issue-1", decisionId: "decision-1", answer: "Use option B", note: "" });
  await act(async () => { resolve({ ...decision, state: "answered", answer: "Use option B" }); });
});

it("does not carry a saved answer receipt into another workspace", async () => {
  vi.spyOn(api, "listDecisions").mockResolvedValue({ items: [decision], next_cursor: "" });
  vi.spyOn(api, "answerDecision").mockResolvedValue({ ...decision, state: "answered", answer: "go" });
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  clients.push(qc);
  const view = render(<QueryClientProvider client={qc}><DecisionsPage /></QueryClientProvider>);
  fireEvent.click(await screen.findByRole("button", { name: /^Go$/ }));
  await screen.findByText("Decision saved with a receipt on the issue.");
  expect(screen.getByRole("alert")).toHaveTextContent("agent continuation was not confirmed");
  vi.mocked(useWorkspaceId).mockReturnValue("workspace-2");
  view.rerender(<QueryClientProvider client={qc}><DecisionsPage /></QueryClientProvider>);
  expect(screen.queryByText("Decision saved with a receipt on the issue.")).not.toBeInTheDocument();
});

it("lists history decisions including answered, dismissed, and withdrawn and loads subsequent pages", async () => {
  const list = vi.spyOn(api, "listDecisions").mockImplementation(async (state, after) => ({
    items: state === "history"
      ? [
        { ...decision, id: "decision-1", state: "answered", answer: "go" },
        { ...decision, id: "decision-3", question: "Stale item?", state: "dismissed", note: "Handled out of band" },
        { ...decision, id: "decision-4", question: "Withdrawn item?", state: "withdrawn", note: "Superseded" },
      ]
      : after ? [{ ...decision, id: "decision-2", question: "Second?" }] : [decision],
    next_cursor: after || state === "history" ? "" : "50",
  }));
  renderPage();
  fireEvent.click(await screen.findByRole("button", { name: "Load more" }));
  await screen.findByText("Second?");
  expect(list).toHaveBeenCalledWith("pending", "50");
  fireEvent.click(screen.getByRole("button", { name: "History" }));
  await waitFor(() => expect(screen.queryByText("Second?")).not.toBeInTheDocument());
  await waitFor(() => expect(screen.getByText("Go")).toBeInTheDocument());
  expect(screen.getByText("Dismissed")).toBeInTheDocument();
  expect(screen.getByText("Handled out of band")).toBeInTheDocument();
  expect(screen.getByText("Withdrawn")).toBeInTheDocument();
  expect(screen.getByText("Superseded")).toBeInTheDocument();
  expect(screen.queryByRole("button", { name: "Go" })).not.toBeInTheDocument();
});

it("dismisses a pending decision in one click without dispatching an agent", async () => {
  let dismissed = false;
  vi.spyOn(api, "listDecisions").mockImplementation(async () => ({ items: dismissed ? [] : [decision], next_cursor: "" }));
  const dismiss = vi.spyOn(api, "dismissDecision").mockImplementation(async () => {
    dismissed = true;
    return { ...decision, state: "dismissed" };
  });
  renderPage();
  fireEvent.click(await screen.findByRole("button", { name: "Dismiss" }));
  await screen.findByText(inbox.decisions.dismissed_receipt);
  expect(dismiss).toHaveBeenCalledWith({ issueId: "issue-1", decisionId: "decision-1", reason: "" });
  await waitFor(() => expect(screen.queryByRole("button", { name: /^Go$/ })).not.toBeInTheDocument());
});

it("shows a stale indicator with owner comment preview and keeps dismiss in the form action row", async () => {
  vi.spyOn(api, "listDecisions").mockResolvedValue({
    items: [{
      ...decision,
      kind: "input",
      stale: true,
      stale_reason: "owner_commented",
      stale_preview: "Looks good, please proceed with staging",
    }],
    next_cursor: "",
  });
  const dismiss = vi.spyOn(api, "dismissDecision").mockResolvedValue({ ...decision, state: "dismissed" });
  renderPage();
  await screen.findByText(inbox.decisions.stale_notice);
  expect(screen.getByText("Looks good, please proceed with staging")).toBeInTheDocument();
  const staleBanner = screen.getByRole("note");
  expect(within(staleBanner).queryByRole("button", { name: "Dismiss" })).toBeNull();
  const submitButton = screen.getByRole("button", { name: "Submit input" });
  const dismissButton = within(submitButton.parentElement!).getByRole("button", { name: "Dismiss" });
  fireEvent.click(dismissButton);
  await screen.findByText(inbox.decisions.dismissed_receipt);
  expect(dismiss).toHaveBeenCalledWith({ issueId: "issue-1", decisionId: "decision-1", reason: "" });
});

it("shows list errors instead of an empty success state", async () => {
  vi.spyOn(api, "listDecisions").mockRejectedValue(new Error("Cannot load"));
  renderPage();
  await screen.findByText("Cannot load");
  expect(screen.queryByText("No decisions need your response.")).not.toBeInTheDocument();
  expect(screen.getByRole("button", { name: "Retry" })).toBeEnabled();
});

it("requests a decision for myself and clears only a confirmed request", async () => {
  vi.spyOn(api, "listDecisions").mockResolvedValue({ items: [], next_cursor: "" });
  const request = vi.spyOn(api, "requestDecision").mockResolvedValue(decision);
  renderPage();
  fireEvent.click(screen.getByText("Request my decision", { selector: "summary" }));
  fireEvent.change(screen.getByLabelText("Issue identifier or ID"), { target: { value: "TEST-1" } });
  fireEvent.change(screen.getByLabelText("Question"), { target: { value: "Proceed?" } });
  fireEvent.click(screen.getByRole("button", { name: "Request my decision" }));
  await screen.findByText("Decision requested.");
  expect(request).toHaveBeenCalledWith({ issueId: "TEST-1", question: "Proceed?", kind: "go_nogo" });
  expect(screen.getByLabelText("Question")).toHaveValue("");
});

it.each(["unknown", "choice"] as const)("does not substitute approval buttons for %s without options", async (kind) => {
  vi.spyOn(api, "listDecisions").mockResolvedValue({ items: [{ ...decision, kind }], next_cursor: "" });
  renderPage();
  const card = (await screen.findByText(decision.question)).closest("article")!;
  expect(within(card).queryByRole("button")).not.toBeInTheDocument();
  expect(within(card).getByRole("alert")).toHaveTextContent("not supported");
});

it("lets the owner pull in a second active agent with Help me decide and excludes the requester", async () => {
  vi.spyOn(api, "listAgents").mockResolvedValue([
    { id: "agent-1", name: "Requester Bot", archived_at: null } as never,
    { id: "agent-2", name: "Reviewer Bot", archived_at: null } as never,
    { id: "agent-3", name: "Archived Bot", archived_at: "2026-01-01T00:00:00Z" } as never,
  ]);
  vi.spyOn(api, "listDecisions").mockResolvedValue({ items: [decision], next_cursor: "" });
  const help = vi.spyOn(api, "helpDecideDecision").mockResolvedValue({
    ...decision,
    review_id: "review-1",
    review_state: "pending",
    reviewer_agent_id: "agent-2",
    trigger_outcomes: [{ target_type: "agent", target_id: "agent-2", status: "queued", reason_code: "" }],
  });
  renderPage();
  const card = (await screen.findByText(decision.question)).closest("article")!;
  fireEvent.click(within(card).getByRole("button", { name: "Help me decide" }));
  const select = within(card).getByLabelText("Reviewer agent");
  expect(within(select).getAllByRole("option").map((o) => o.textContent)).toEqual(["Reviewer Bot"]);
  fireEvent.change(within(card).getByLabelText("Guidance for reviewer (optional)"), {
    target: { value: "Check rollback plan" },
  });
  fireEvent.click(within(card).getByRole("button", { name: "Ask agent to review" }));
  await screen.findByText("Waiting for independent review from Reviewer Bot.");
  expect(help).toHaveBeenCalledWith({
    issueId: "issue-1",
    decisionId: "decision-1",
    reviewerAgentId: "agent-2",
    note: "Check rollback plan",
  });
});

it("shows blocked dispatch alert instead of queued and allows reselecting another reviewer", async () => {
  vi.spyOn(api, "listAgents").mockResolvedValue([
    { id: "agent-2", name: "Unbound Bot", archived_at: null } as never,
    { id: "agent-3", name: "Ready Bot", archived_at: null } as never,
  ]);
  vi.spyOn(api, "listDecisions").mockResolvedValue({ items: [decision], next_cursor: "" });
  vi.spyOn(api, "helpDecideDecision").mockResolvedValue({
    ...decision,
    review_id: "review-1",
    review_state: "failed",
    reviewer_agent_id: "agent-2",
    trigger_outcomes: [{ target_type: "agent", target_id: "agent-2", status: "blocked", reason_code: "target_unavailable" }],
  });
  renderPage();
  const card = (await screen.findByText(decision.question)).closest("article")!;
  fireEvent.click(within(card).getByRole("button", { name: "Help me decide" }));
  fireEvent.click(within(card).getByRole("button", { name: "Ask agent to review" }));
  await screen.findByRole("alert");
  expect(screen.getByRole("alert")).toHaveTextContent("Could not dispatch Unbound Bot for review.");
  expect(screen.queryByText(inbox.decisions.help_decide_queued)).not.toBeInTheDocument();
  expect(within(card).getByLabelText("Reviewer agent")).toBeEnabled();
});

it("updates inline IssueDecision from pending review to disagreement without remounting", async () => {
  vi.spyOn(api, "listAgents").mockResolvedValue([
    { id: "agent-2", name: "Reviewer Bot", archived_at: null } as never,
  ]);
  vi.spyOn(api, "helpDecideDecision").mockResolvedValue({
    ...decision,
    review_id: "review-1",
    review_state: "pending",
    reviewer_agent_id: "agent-2",
    trigger_outcomes: [{ target_type: "agent", target_id: "agent-2", status: "queued", reason_code: "" }],
  });
  const baseIssue = {
    id: "issue-1",
    identifier: "TEST-1",
    title: "Release decision",
    metadata: {
      "decision.id": "decision-1",
      "decision.owner_id": "member-1",
      "decision.state": "pending",
      "decision.question": "Ship to staging?",
      "decision.kind": "go_nogo",
      "decision.requested_at": "2026-04-17T00:00:00Z",
      "decision.requested_by": "agent:agent-1",
      "decision.recommended_choice": "go",
    },
  };
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const { rerender } = render(
    <QueryClientProvider client={client}>
      <IssueDecision issue={baseIssue} />
    </QueryClientProvider>,
  );
  fireEvent.click(screen.getByRole("button", { name: "Help me decide" }));
  fireEvent.click(await screen.findByRole("button", { name: "Ask agent to review" }));
  await screen.findByText("Waiting for independent review from Reviewer Bot.");

  rerender(
    <QueryClientProvider client={client}>
      <IssueDecision issue={{
        ...baseIssue,
        metadata: {
          ...baseIssue.metadata,
          "decision.review_id": "review-1",
          "decision.review_state": "disagreed",
          "decision.reviewer_agent_id": "agent-2",
          "decision.reviewer_choice": "no_go",
          "decision.reviewer_note": "Rollback migration is untested.",
        },
      }} />
    </QueryClientProvider>,
  );
  expect(screen.getByText(inbox.decisions.help_decide_disagreed)).toBeInTheDocument();
  expect(screen.getByText("Rollback migration is untested.")).toBeInTheDocument();
  expect(screen.getByRole("button", { name: /^Go$/ })).toBeEnabled();
  expect(screen.getByRole("button", { name: /^No-go$/ })).toBeEnabled();
});

it("shows canonical recommended_choice alongside reviewer position when prose is empty, and consensus badge in history", async () => {
  vi.spyOn(api, "listAgents").mockResolvedValue([
    { id: "agent-2", name: "Reviewer Bot", archived_at: null } as never,
  ]);
  vi.spyOn(api, "listDecisions").mockImplementation(async (state) => ({
    items: state === "pending"
      ? [{
          ...decision,
          kind: "choice",
          options: ["Internal", "Partners"],
          recommendation: "",
          recommended_choice: "Partners",
          review_state: "disagreed",
          reviewer_agent_id: "agent-2",
          reviewer_choice: "Internal",
          reviewer_note: "Rollback migration is untested.",
        }]
      : [{
          ...decision,
          id: "decision-2",
          state: "answered",
          answer: "go",
          closed_by: "consensus:agent-2",
          review_state: "agreed",
          reviewer_agent_id: "agent-2",
        }],
    next_cursor: "",
  }));
  renderPage();
  const region = await screen.findByRole("region");
  expect(within(region).getByText("Partners")).toBeInTheDocument();
  expect(within(region).getByText("Reviewer (Reviewer Bot)")).toBeInTheDocument();
  expect(within(region).getByText("Rollback migration is untested.")).toBeInTheDocument();
  fireEvent.click(screen.getByRole("button", { name: "History" }));
  await screen.findByText(inbox.decisions.answered_consensus);
});

it("renders multi-question form decisions with pre-selected recommended defaults, allows overrides, and formats answered history", async () => {
  const formQuestions = [
    {
      id: "relay",
      title: "Escalation policy",
      options: [
        { label: "Auto-advance after 4h", description: "Up to 3 rounds per head", recommended: true },
        { label: "Manual follow-up", description: "Single ping only", recommended: false },
      ],
    },
    {
      id: "scope",
      title: "Rollout scope",
      options: [
        { label: "Pilot only", description: "Safest initial blast radius", recommended: true },
        { label: "All workspaces", description: "Immediate global rollout", recommended: false },
      ],
    },
  ];
  vi.spyOn(api, "listDecisions").mockImplementation(async (state) => ({
    items: state === "pending"
      ? [{
          ...decision,
          id: "decision-form-1",
          question: "Approve rollout defaults",
          kind: "form",
          questions: formQuestions,
        }]
      : [{
          ...decision,
          id: "decision-form-1",
          question: "Approve rollout defaults",
          kind: "form",
          questions: formQuestions,
          state: "answered",
          answer: JSON.stringify({ relay: "Auto-advance after 4h", scope: "All workspaces" }),
        }],
    next_cursor: "",
  }));
  const write = vi.spyOn(api, "answerDecision").mockResolvedValue({
    ...decision,
    id: "decision-form-1",
    kind: "form",
    questions: formQuestions,
    state: "answered",
    answer: JSON.stringify({ relay: "Auto-advance after 4h", scope: "All workspaces" }),
  });

  renderPage();
  const card = (await screen.findByText("Approve rollout defaults")).closest("article")!;
  expect(within(card).getByLabelText(/Auto-advance after 4h/)).toBeChecked();
  expect(within(card).getByLabelText(/Pilot only/)).toBeChecked();
  expect(within(card).getByText("Up to 3 rounds per head")).toBeInTheDocument();
  expect(within(card).queryByRole("button", { name: inbox.decisions.help_decide })).toBeNull();

  fireEvent.click(within(card).getByLabelText(/All workspaces/));
  fireEvent.change(within(card).getByLabelText(inbox.decisions.additional_notes), { target: { value: "Monitor error rate" } });
  fireEvent.click(within(card).getByRole("button", { name: inbox.decisions.confirm_and_submit }));

  await screen.findByText(inbox.decisions.saved);
  expect(write).toHaveBeenCalledWith({
    issueId: "issue-1",
    decisionId: "decision-form-1",
    answer: JSON.stringify({ relay: "Auto-advance after 4h", scope: "All workspaces" }),
    note: "Monitor error rate",
  });

  fireEvent.click(screen.getByRole("button", { name: "History" }));
  await screen.findByText("1. Escalation policy:");
  expect(screen.getByText("Auto-advance after 4h")).toBeInTheDocument();
  expect(screen.getByText("All workspaces")).toBeInTheDocument();
});

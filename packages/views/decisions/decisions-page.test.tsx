import type { ReactNode } from "react";
import { act, cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { api } from "@multica/core/api";
import { useWorkspaceId } from "@multica/core/hooks";
import type { Decision } from "@multica/core/decisions/schema";
import { DecisionsPage, IssueDecision } from "./decisions-page";
import inbox from "../locales/en/inbox.json";

vi.mock("@multica/core/api", () => ({ api: { listDecisions: vi.fn(), answerDecision: vi.fn(), requestDecision: vi.fn() } }));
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
vi.mock("../i18n", () => ({ useT: () => ({ t: (selector: (resources: typeof inbox) => string) => selector(inbox) }) }));

const decision: Decision = {
  id: "decision-1", issue_id: "issue-1", identifier: "TEST-1", title: "Ship",
  owner_id: "member-1", question: "Proceed to staging?", kind: "go_nogo",
  state: "pending", requested_at: "", requested_by: "agent:agent-1",
  answer: "", note: "", responded_at: "",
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

it("lists answered decisions and loads subsequent pages", async () => {
  const list = vi.spyOn(api, "listDecisions").mockImplementation(async (state, after) => ({
    items: after ? [{ ...decision, id: "decision-2", question: "Second?" }] : [{ ...decision, state, answer: state === "answered" ? "go" : "" }],
    next_cursor: after || state === "answered" ? "" : "50",
  }));
  renderPage();
  fireEvent.click(await screen.findByRole("button", { name: "Load more" }));
  await screen.findByText("Second?");
  expect(list).toHaveBeenCalledWith("pending", "50");
  fireEvent.click(screen.getByRole("button", { name: "Answered" }));
  await waitFor(() => expect(screen.queryByText("Second?")).not.toBeInTheDocument());
  await waitFor(() => expect(screen.getByText("Go")).toBeInTheDocument());
  expect(screen.queryByRole("button", { name: "Go" })).not.toBeInTheDocument();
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

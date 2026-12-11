import type { ReactNode } from "react";
import { cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { api } from "@multica/core/api";
import type { Decision } from "@multica/core/decisions/schema";
import { DecisionsPage } from "./decisions-page";
import inbox from "../locales/en/inbox.json";

vi.mock("@multica/core/api", () => ({ api: { listDecisions: vi.fn(), answerDecision: vi.fn(), requestDecision: vi.fn() } }));
vi.mock("@multica/core/hooks", () => ({ useWorkspaceId: () => "workspace-1" }));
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
};

const clients: QueryClient[] = [];
function renderPage() {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } });
  clients.push(qc);
  return render(<QueryClientProvider client={qc}><DecisionsPage /></QueryClientProvider>);
}
afterEach(() => { cleanup(); clients.splice(0).forEach((qc) => qc.clear()); vi.restoreAllMocks(); });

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
  expect(screen.getByRole("link")).toHaveAttribute("href", "/acme/issues/issue-1");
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
  resolve({ ...decision, state: "answered", answer: "Use option B" });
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

it("does not substitute approval buttons for an unknown decision kind", async () => {
  vi.spyOn(api, "listDecisions").mockResolvedValue({ items: [{ ...decision, kind: "unknown" }], next_cursor: "" });
  renderPage();
  const card = (await screen.findByText(decision.question)).closest("article")!;
  expect(within(card).queryByRole("button")).not.toBeInTheDocument();
  expect(within(card).getByRole("alert")).toHaveTextContent("not supported");
});

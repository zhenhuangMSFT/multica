import "./env";
import { expect, test as base } from "@playwright/test";
import pg from "pg";
import { createTestApi } from "./helpers";
import type { TestApiClient } from "./fixtures";

const content = "Which report should I prepare?\n\n```options\nSummary report\nDetailed report\n```";
base.setTimeout(120_000);
const test = base.extend<{ conversation: { api: TestApiClient; db: pg.Client; userId: string; agentId: string; workspace: { id: string; slug: string } } }>({
  conversation: async ({ page }, use) => {
    const api = await createTestApi();
    const db = new pg.Client(process.env.DATABASE_URL);
    await db.connect();
    let agentId: string | undefined;
    let runtimeId: string | undefined;
    try {
      const workspace = (await api.getWorkspaces())[0]!;
      const user = await db.query('SELECT id FROM "user" WHERE email = $1', [api.getEmail()]);
      const userId = user.rows[0].id as string;
      const runtime = await db.query(`INSERT INTO agent_runtime (workspace_id, name, runtime_mode, provider, status, last_seen_at, owner_id)
        VALUES ($1, 'Options test', 'cloud', 'e2e_options', 'online', now(), $2) RETURNING id`, [workspace.id, userId]);
      runtimeId = runtime.rows[0].id;
      const agent = await db.query(`INSERT INTO agent (workspace_id, name, owner_id, runtime_mode, runtime_config, runtime_id)
        VALUES ($1, 'Report assistant', $2, 'cloud', '{}'::jsonb, $3) RETURNING id`, [workspace.id, userId, runtimeId]);
      agentId = agent.rows[0].id;
      await page.addInitScript((token) => localStorage.setItem("multica_token", token!), api.getToken());
      await use({ api, db, agentId: agentId!, userId, workspace });
    } finally {
      await api.cleanup();
      if (agentId) await db.query("DELETE FROM agent WHERE id = $1", [agentId]);
      if (runtimeId) await db.query("DELETE FROM agent_runtime WHERE id = $1", [runtimeId]);
      await db.end();
    }
  },
});

test("clicking an agent option posts the visible text to the proposing comment", async ({ page, conversation }, testInfo) => {
  const { api, db, agentId, userId, workspace } = conversation;
  const issue = await api.createIssue("Choose a report format");
  const root = await db.query(`INSERT INTO comment (workspace_id, issue_id, author_type, author_id, content)
    VALUES ($1, $2, 'member', $3, 'What report formats are available?') RETURNING id`, [workspace.id, issue.id, userId]);
  const proposal = await db.query(`INSERT INTO comment (workspace_id, issue_id, author_type, author_id, content, parent_id)
    VALUES ($1, $2, 'agent', $3, $4, $5) RETURNING id`, [workspace.id, issue.id, agentId,
    content, root.rows[0].id]);

  await page.setViewportSize({ width: 1440, height: 1100 });
  await page.goto(`/${workspace.slug}/issues/${issue.identifier}`, { waitUntil: "domcontentloaded" });
  const choice = page.getByRole("button", { name: "Summary report", exact: true });
  await expect(choice).toBeVisible({ timeout: 45_000 });
  await choice.locator('xpath=ancestor::*[@data-comment-content]').screenshot({ path: testInfo.outputPath("choices.png") });
  const posted = page.waitForResponse((response) => response.request().method() === "POST" && response.url().endsWith(`/api/issues/${issue.id}/comments`));
  let release!: () => void;
  const gate = new Promise<void>((resolve) => { release = resolve; });
  await page.route(`**/api/issues/${issue.id}/comments`, async (route) => {
    if (route.request().method() === "POST") await gate;
    await route.continue();
  });
  await choice.click();
  try {
    await page.getByRole("button", { name: "Collapse thread" }).press("Enter");
    await expect(choice).toHaveCount(0);
    await page.getByRole("button", { name: "Expand thread" }).press("Enter");
    await expect(choice).toBeDisabled();
    await expect(page.getByRole("button", { name: "Detailed report" })).toBeDisabled();
  } finally {
    release();
  }
  const response = await posted;
  expect(response.status()).toBe(201);
  const reply = await response.json();
  expect(reply).toMatchObject({ content: "Summary report", parent_id: proposal.rows[0].id, author_type: "member" });
  await page.getByRole("button", { name: "Collapse thread" }).press("Enter");
  await page.getByRole("button", { name: "Expand thread" }).press("Enter");
  await expect(choice).toBeDisabled();
  await expect(page.getByText("Sent: Summary report", { exact: true })).toBeVisible();
  await page.reload({ waitUntil: "domcontentloaded" });
  await expect(page.locator(`[data-comment-content="${reply.id}"]`)).toHaveText("Summary report");
});

test("clicking a chat option sends one user message to that session", async ({ page, conversation }, testInfo) => {
  const { db, agentId, userId, workspace } = conversation;
  const session = await db.query(`INSERT INTO chat_session (workspace_id, agent_id, creator_id, title, status)
    VALUES ($1, $2, $3, 'Report formats', 'active') RETURNING id`, [workspace.id, agentId, userId]);
  const sessionId = session.rows[0].id;
  try {
    await db.query("INSERT INTO chat_message (chat_session_id, role, content) VALUES ($1, 'assistant', $2)", [sessionId, content]);
    await page.goto(`/${workspace.slug}/chat?session=${sessionId}`, { waitUntil: "domcontentloaded" });
    const choice = page.getByRole("button", { name: "Detailed report", exact: true });
    await expect(choice).toBeEnabled({ timeout: 45_000 });
    await choice.locator('xpath=ancestor::*[@data-rich-content]').screenshot({ path: testInfo.outputPath("chat-choices.png") });
    const posted = page.waitForResponse((response) => response.request().method() === "POST" && response.url().endsWith(`/api/chat/sessions/${sessionId}/messages`));
    await choice.click();
    expect((await posted).status()).toBe(201);
    const replies = await db.query("SELECT content FROM chat_message WHERE chat_session_id = $1 AND role = 'user'", [sessionId]);
    expect(replies.rows).toEqual([{ content: "Detailed report" }]);
  } finally {
    await db.query("DELETE FROM chat_session WHERE id = $1", [sessionId]);
  }
});

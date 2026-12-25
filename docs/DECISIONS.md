# Decisions

Web and desktop have a workspace-scoped **Decisions** page in the personal navigation. It lists explicit requests addressed to the signed-in member, with pending and answered views, issue links, go/no-go buttons, free-text input, optional notes, and pagination.

Requests are explicit, not inferred from blocked issues, mentions, notification read state, or prose. Existing issues do not become decision requests automatically. A member can request their own decision from the page using an issue identifier and a question. Agents can request a member's decision using:

```text
multica issue decision request <issue-id> --owner <member-user-id> --kind go_nogo --question-file <file> --output json
```

When offering alternatives, register them as structured choices, not just prose:

```text
multica issue decision request <issue-id> --owner <member-user-id> --kind choice --question "Which audience?" --option "Internal" --option "Partners" --option "Everyone" --output json
```

Supply 2–10 distinct single-line labels (up to 200 UTF-8 bytes each). When `--recommended-choice` matches an option, the UI highlights and pre-selects it; otherwise nothing is preselected. The member selects one option, optionally adds a note, and submits. The answer is the selected label, not its position. The server rejects unlisted answers. Existing prose is not parsed into options.

When a decision bundles multiple related design tradeoffs, use `--kind form` with `--questions-file <file>` (a UTF-8 JSON array of 1–8 questions inside the current working directory):

```text
multica issue decision request <issue-id> --owner <member-user-id> --kind form --question "Approve rollout defaults" --questions-file ./questions.json --output json
```

Each question has an optional `id` (auto-assigned `q1`..`qN` if omitted), a `title` (up to 240 bytes), and 2–8 distinct `options` (`label`, optional 1-line `description`, and optional `recommended: true` on at most one option per question). Recommended options are pre-selected as radio cards so the owner can confirm defaults in one click or override any question, plus an optional free-text note. The recorded `decision.answer` is a canonical JSON object mapping each question `id` to its selected `label`, and the issue receipt formats it as a numbered list.

Use `--kind input` for a written answer. The UTF-8 question file must be inside the current working directory. `--question` is an alternative. Include `--context`, `--recommendation`, and `--consequences` when needed to decide safely; context defaults to an excerpt of the issue description. Each is limited to 1200 bytes.

Reuse existing decision issues rather than creating duplicates. One request may be pending on an issue at a time. Once answered, the same issue can receive a follow-up; every earlier answer remains in the Answered view and issue history. Requests must be explicitly registered; issue titles, mentions and blocked status are not approval signals. The agent runtime brief instructs agents to register requests as part of asking members for decisions.

Only the addressed human member can answer directly, or click **Help me decide** to request an independent second opinion from another active workspace agent. Owner-requested consensus records two distinct agents' matching choices, not human approval. Disagreement stays pending. Responses persist atomically with an immutable, visible issue comment containing the question, answer, note, identity, and timestamp. If receipt creation fails, the answer rolls back. Concurrent or repeated responses return a conflict, not a second approval or continuation.

For agent-originated requests, the receipt addresses the requesting agent through the existing comment dispatch path, preserving invocation permissions, originator identity, budget, and queue/coalescing rules. No unrelated assignee is notified. The API returns `trigger_outcomes`; the page distinguishes a saved answer from unconfirmed/blocked continuation and links back to the issue. Do not retry a saved answer or add a duplicate wakeup for the same answer. Existing explicitly configured metadata wakeups still apply.

An answer does not change issue status, assign work, merge, or deploy. It is not blanket permission beyond the recorded scope. Agents inspect the issue receipt and metadata before continuing.

## API and storage

All endpoints require authentication and workspace membership.

- `GET /api/decisions?state=pending|answered&after=<cursor>` lists the caller's requests in the selected workspace, 50 per page. The response contains `items` and opaque `next_cursor` (empty at the end). History pagination distinguishes multiple decisions on one issue.
- `POST /api/issues/{id}/decision` accepts `owner_id`, `question`, `kind` (`go_nogo`, `input`, `choice`, or `form`), and optional `context`, `recommendation`, `consequences`. Only `choice` takes an `options` array of labels, in display order; only `form` takes a `questions` array of 1–8 structured questions with `options` (`label`, optional `description`, optional `recommended`). Human callers may omit `owner_id` to request their own decision; agents must provide it.
- `POST /api/issues/{id}/decision/respond` accepts `decision_id`, `answer`, and optional `note`. Go/no-go answers are `go` or `no_go`; input answers must be nonempty; form answers must be a **JSON-encoded string** (up to 4,000 bytes) mapping every question `id` to one of its listed option labels:

```json
{
  "decision_id": "<uuid>",
  "answer": "{\"q1\":\"Auto-advance after 4h\",\"q2\":\"Staging first\"}",
  "note": "Keep staging gate for 24h"
}
```

The current request uses reserved `decision.*` primitive keys in existing issue metadata; immutable system-comment snapshots preserve answered history. Generic metadata set/delete and comment edit/delete cannot forge or alter decision state/receipts. No schema migration is required. The existing 50-key and 8KB metadata limits apply; questions and notes each have a 2,000-byte limit, and answers have a 2,000-byte limit (`4,000` bytes for `form`). **The metadata budget covers the whole decision lifecycle, not just the pending request**: creation runs a snapshot preflight against the issue's existing metadata to reserve space for the largest canonical answer, terminal timestamps/closure keys, and note headroom (it is not a persistent lock against later unrelated metadata writes), and note/reason limits reflect remaining metadata space on that issue.

Agents can inspect answers using `multica issue metadata list`, filter using `--metadata decision.state=answered`, or use existing metadata-condition wakeups. New requests and responses publish the existing `issue_metadata:changed` event; clients refresh on changes and reconnect.

## Release readiness

Build the frontend, backend, and `multica` CLI/runtime from the same delivered revision. Updating only the web image does not add the decision endpoints, and an older host CLI/runtime does not provide the request command or updated agent brief. The standard images or an unmerged base branch do not include this feature.

No database migration, access-control expansion, or new persistent service is part of this change. Integration, host binary replacement, and deployment remain separate operator-controlled actions. Preserve existing databases and runtime profiles.

After an authorized release, register pending requests on the existing decision issues through the request API/CLI, using their explicit question and accountable member. Do not infer approvals from prose, bulk-convert blocked issues, or create duplicate issues. Check that the member sees the request, can open the source issue, and receives a visible issue receipt and an accurate continuation outcome after answering. A second request on the same issue must preserve the first answer in history.

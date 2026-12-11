# Decisions

Web and desktop have a workspace-scoped **Decisions** page in the personal navigation. It lists explicit requests addressed to the signed-in member, with pending and answered views, issue links, go/no-go buttons, free-text input, optional notes, and pagination.

Requests are explicit, not inferred from blocked issues, mentions, notification read state, or prose. Existing issues do not become decision requests automatically. A member can request their own decision from the page using an issue identifier and a question. Agents can request a member's decision using:

```text
multica issue decision request <issue-id> --owner <member-user-id> --kind go_nogo --question-file <file> --output json
```

Use `--kind input` for a written answer. The UTF-8 question file must be inside the current working directory. `--question` is an alternative. One decision is supported per issue; create a separate issue for each follow-up decision.

Only the addressed human member can answer. Responses persist atomically, including notes, request provenance, and timestamps. Concurrent or repeated responses return a conflict, not a second approval. A recorded answer does **not** change status, assign work, merge, deploy, or launch a run. Existing explicitly configured issue-metadata wakeups still apply.

## API and storage

All endpoints require authentication and workspace membership.

- `GET /api/decisions?state=pending|answered&after=<issue-number>` lists the caller's requests in the selected workspace, 50 per page. The response contains `items` and `next_cursor` (empty at the end).
- `POST /api/issues/{id}/decision` accepts `owner_id`, `question`, and `kind` (`go_nogo` or `input`). Human callers may omit `owner_id` to request their own decision; agents must provide it.
- `POST /api/issues/{id}/decision/respond` accepts `decision_id`, `answer`, and optional `note`. Go/no-go answers are `go` or `no_go`; input answers must be nonempty.

Decision fields use reserved `decision.*` primitive keys in the existing issue metadata. Generic metadata set/delete cannot mutate these keys. This requires no schema migration. The existing 50-key and 8KB metadata limits apply; questions, answers and notes each have a 2000-byte limit.

Agents can inspect answers using `multica issue metadata list`, filter using `--metadata decision.state=answered`, or use existing metadata-condition wakeups. New requests and responses publish the existing `issue_metadata:changed` event; clients refresh on changes and reconnect.

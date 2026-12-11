-- name: ListMyDecisions :many
SELECT i.id, i.title, i.number, w.issue_prefix, i.metadata
FROM issue i JOIN workspace w ON w.id = i.workspace_id
WHERE i.workspace_id = sqlc.arg('workspace_id')
  AND i.metadata ->> 'decision.owner_id' = sqlc.arg('owner_id')::text
  AND i.metadata ->> 'decision.state' = sqlc.arg('state')::text
  AND i.number > sqlc.arg('after_number')::integer
ORDER BY i.number
LIMIT 51;

-- name: CreateIssueDecision :one
UPDATE issue SET metadata = metadata || sqlc.arg('patch')::jsonb,
  revision = revision + 1, updated_at = now(),
  last_activity_at = GREATEST(COALESCE(last_activity_at, updated_at), now())
WHERE id = sqlc.arg('id') AND workspace_id = sqlc.arg('workspace_id')
  AND NOT metadata ? 'decision.id'
  AND (SELECT count(*) FROM jsonb_object_keys(metadata || sqlc.arg('patch')::jsonb)) <= 50
RETURNING metadata, revision;

-- name: RespondToIssueDecision :one
UPDATE issue SET metadata = metadata || sqlc.arg('patch')::jsonb,
  revision = revision + 1, updated_at = now(),
  last_activity_at = GREATEST(COALESCE(last_activity_at, updated_at), now())
WHERE id = sqlc.arg('id') AND workspace_id = sqlc.arg('workspace_id')
  AND metadata ->> 'decision.id' = sqlc.arg('decision_id')::text
  AND metadata ->> 'decision.owner_id' = sqlc.arg('owner_id')::text
  AND metadata ->> 'decision.state' = 'pending'
RETURNING metadata, revision;

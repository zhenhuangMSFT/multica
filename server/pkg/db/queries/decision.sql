-- name: ListMyDecisions :many
WITH decisions AS (
  SELECT i.id, i.title, i.number, w.issue_prefix, i.metadata
  FROM issue i JOIN workspace w ON w.id = i.workspace_id
  WHERE i.workspace_id = sqlc.arg('workspace_id')
    AND i.metadata ->> 'decision.state' = sqlc.arg('state')::text
    -- Queue visibility only: never manufacture a formal answer or dispatch a run.
    AND (sqlc.arg('state')::text <> 'pending' OR (
      i.status NOT IN ('done', 'cancelled')
      AND NOT EXISTS (
        SELECT 1 FROM issue_status s WHERE s.workspace_id = i.workspace_id
          AND s.key = i.status AND s.category IN ('done', 'closed'))
      AND NOT EXISTS (
        SELECT 1 FROM comment c WHERE c.workspace_id = i.workspace_id AND c.issue_id = i.id
          AND c.type = 'comment' AND c.author_type = 'member'
          AND c.author_id::text = i.metadata ->> 'decision.owner_id'
          AND c.created_at > CASE WHEN pg_input_is_valid(i.metadata ->> 'decision.requested_at', 'timestamptz')
            THEN (i.metadata ->> 'decision.requested_at')::timestamptz END
          AND CASE i.metadata ->> 'decision.kind'
            WHEN 'choice' THEN btrim(c.content, E' \t\r\n') = ANY(string_to_array(i.metadata ->> 'decision.options', E'\n'))
            WHEN 'go_nogo' THEN lower(btrim(c.content, E' \t\r\n')) IN ('go', 'no_go', 'no-go')
            ELSE false END)
    ))
    AND (sqlc.arg('state')::text <> 'answered' OR NOT EXISTS (
      SELECT 1 FROM comment c WHERE c.issue_id = i.id AND c.workspace_id = i.workspace_id
        AND c.type = 'system' AND c.content LIKE '<!--multica-decision:%'
        AND replace(c.quick_action_id::text, '-', '') = replace(i.metadata ->> 'decision.id', '-', '')))
  UNION ALL
  SELECT i.id, i.title, i.number, w.issue_prefix,
    substring(split_part(c.content, '-->', 1) from length('<!--multica-decision:') + 1)::jsonb AS metadata
  FROM comment c JOIN issue i ON i.id = c.issue_id AND i.workspace_id = c.workspace_id
    JOIN workspace w ON w.id = i.workspace_id
  WHERE c.workspace_id = sqlc.arg('workspace_id') AND sqlc.arg('state')::text = 'answered'
    AND c.type = 'system' AND c.content LIKE '<!--multica-decision:%'
)
SELECT id, title, number, issue_prefix, metadata FROM decisions
WHERE metadata ->> 'decision.owner_id' = sqlc.arg('owner_id')::text
  AND (number, metadata ->> 'decision.id') >
    (sqlc.arg('after_number')::integer, sqlc.arg('after_id')::text)
ORDER BY number, metadata ->> 'decision.id'
LIMIT 51;

-- name: CreateIssueDecision :one
UPDATE issue AS i SET metadata = metadata || sqlc.arg('patch')::jsonb,
  revision = revision + 1, updated_at = now(),
  last_activity_at = GREATEST(COALESCE(last_activity_at, updated_at), now())
WHERE i.id = sqlc.arg('id') AND i.workspace_id = sqlc.arg('workspace_id')
  AND i.status NOT IN ('done', 'cancelled')
  AND NOT EXISTS (
    SELECT 1 FROM issue_status s WHERE s.workspace_id = i.workspace_id
      AND s.key = i.status AND s.category IN ('done', 'closed'))
  AND (NOT metadata ? 'decision.id' OR
    (metadata ->> 'decision.state' = 'answered' AND
     metadata ->> 'decision.id' = sqlc.arg('previous_id')::text))
  AND (SELECT count(*) FROM jsonb_object_keys(metadata || sqlc.arg('patch')::jsonb)) <= 50
RETURNING metadata, revision;

-- name: InsertDecisionReceipt :one
INSERT INTO comment (id, issue_id, workspace_id, author_type, author_id, content, type, quick_action_id)
VALUES (sqlc.arg('id'), sqlc.arg('issue_id'), sqlc.arg('workspace_id'), 'member',
  sqlc.arg('author_id'), sqlc.arg('content'), 'system', sqlc.arg('decision_id'))
RETURNING *;

-- name: RespondToIssueDecision :one
UPDATE issue SET metadata = metadata || sqlc.arg('patch')::jsonb,
  revision = revision + 1, updated_at = now(),
  last_activity_at = GREATEST(COALESCE(last_activity_at, updated_at), now())
WHERE id = sqlc.arg('id') AND workspace_id = sqlc.arg('workspace_id')
  AND metadata ->> 'decision.id' = sqlc.arg('decision_id')::text
  AND metadata ->> 'decision.owner_id' = sqlc.arg('owner_id')::text
  AND metadata ->> 'decision.state' = 'pending'
RETURNING metadata, revision;

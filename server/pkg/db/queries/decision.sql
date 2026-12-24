-- name: ListMyDecisions :many
WITH decisions AS (
  SELECT i.id, i.title, i.number, i.status AS issue_status, w.issue_prefix, i.metadata,
    COALESCE(oc.content, '')::text AS latest_owner_comment_content,
    oc.created_at AS latest_owner_comment_at
  FROM issue i JOIN workspace w ON w.id = i.workspace_id
  LEFT JOIN LATERAL (
    SELECT c.content, c.created_at
    FROM comment c
    WHERE sqlc.arg('state')::text = 'pending'
      AND c.workspace_id = i.workspace_id AND c.issue_id = i.id
      AND c.type = 'comment' AND c.author_type = 'member'
      AND c.deleted_at IS NULL
      AND c.author_id::text = i.metadata ->> 'decision.owner_id'
      AND c.created_at > CASE WHEN pg_input_is_valid(i.metadata ->> 'decision.requested_at', 'timestamptz')
        THEN (i.metadata ->> 'decision.requested_at')::timestamptz END
    ORDER BY c.created_at DESC
    LIMIT 1
  ) oc ON true
  WHERE i.workspace_id = sqlc.arg('workspace_id')
    AND (
      (sqlc.arg('state')::text = 'history' AND i.metadata ->> 'decision.state' IN ('answered', 'dismissed', 'withdrawn'))
      OR (sqlc.arg('state')::text <> 'history' AND i.metadata ->> 'decision.state' = sqlc.arg('state')::text)
    )
    -- Queue visibility only: never manufacture a formal answer or dispatch a run.
    AND (sqlc.arg('state')::text <> 'pending' OR (
      i.status NOT IN ('done', 'cancelled')
      AND NOT EXISTS (
        SELECT 1 FROM issue_status s WHERE s.workspace_id = i.workspace_id
          AND s.key = i.status AND s.category IN ('done', 'closed'))
      AND NOT EXISTS (
        SELECT 1 FROM comment c WHERE c.workspace_id = i.workspace_id AND c.issue_id = i.id
          AND c.type = 'comment' AND c.author_type = 'member'
          AND c.deleted_at IS NULL
          AND c.author_id::text = i.metadata ->> 'decision.owner_id'
          AND c.created_at > CASE WHEN pg_input_is_valid(i.metadata ->> 'decision.requested_at', 'timestamptz')
            THEN (i.metadata ->> 'decision.requested_at')::timestamptz END
          AND CASE i.metadata ->> 'decision.kind'
            WHEN 'choice' THEN btrim(c.content, E' \t\r\n') = ANY(string_to_array(i.metadata ->> 'decision.options', E'\n'))
            WHEN 'go_nogo' THEN lower(btrim(c.content, E' \t\r\n')) IN ('go', 'no_go', 'no-go')
            ELSE false END)
    ))
    AND (sqlc.arg('state')::text = 'pending' OR NOT EXISTS (
      SELECT 1 FROM comment c WHERE c.issue_id = i.id AND c.workspace_id = i.workspace_id
        AND c.type = 'system' AND c.content LIKE '<!--multica-decision:%'
        AND replace(c.quick_action_id::text, '-', '') = replace(i.metadata ->> 'decision.id', '-', '')))
  UNION ALL
  SELECT i.id, i.title, i.number, i.status AS issue_status, w.issue_prefix,
    substring(split_part(c.content, '-->', 1) from length('<!--multica-decision:') + 1)::jsonb AS metadata,
    ''::text AS latest_owner_comment_content,
    NULL::timestamptz AS latest_owner_comment_at
  FROM comment c JOIN issue i ON i.id = c.issue_id AND i.workspace_id = c.workspace_id
    JOIN workspace w ON w.id = i.workspace_id
  WHERE c.workspace_id = sqlc.arg('workspace_id')
    AND sqlc.arg('state')::text IN ('history', 'answered', 'dismissed', 'withdrawn')
    AND c.type = 'system' AND c.content LIKE '<!--multica-decision:%'
)
SELECT id, title, number, issue_status, issue_prefix, metadata,
  latest_owner_comment_content, latest_owner_comment_at
FROM decisions
WHERE metadata ->> 'decision.owner_id' = sqlc.arg('owner_id')::text
  AND (
    (sqlc.arg('state')::text = 'history' AND metadata ->> 'decision.state' IN ('answered', 'dismissed', 'withdrawn'))
    OR (sqlc.arg('state')::text <> 'history' AND metadata ->> 'decision.state' = sqlc.arg('state')::text)
  )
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
    (metadata ->> 'decision.state' IN ('answered', 'dismissed', 'withdrawn') AND
     metadata ->> 'decision.id' = sqlc.arg('previous_id')::text))
  AND (SELECT count(*) FROM jsonb_object_keys(metadata || sqlc.arg('patch')::jsonb)) <= 50
RETURNING metadata, revision;

-- name: InsertDecisionReceipt :one
INSERT INTO comment (id, issue_id, workspace_id, author_type, author_id, content, type, quick_action_id)
VALUES (sqlc.arg('id'), sqlc.arg('issue_id'), sqlc.arg('workspace_id'), sqlc.arg('author_type')::text,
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

-- name: CloseIssueDecision :one
UPDATE issue SET metadata = metadata || sqlc.arg('patch')::jsonb,
  revision = revision + 1, updated_at = now(),
  last_activity_at = GREATEST(COALESCE(last_activity_at, updated_at), now())
WHERE id = sqlc.arg('id') AND workspace_id = sqlc.arg('workspace_id')
  AND metadata ->> 'decision.id' = sqlc.arg('decision_id')::text
  AND metadata ->> 'decision.state' = 'pending'
RETURNING *;

-- name: StartIssueDecisionReview :one
UPDATE issue SET metadata = metadata || sqlc.arg('patch')::jsonb,
  revision = revision + 1, updated_at = now(),
  last_activity_at = GREATEST(COALESCE(last_activity_at, updated_at), now())
WHERE id = sqlc.arg('id') AND workspace_id = sqlc.arg('workspace_id')
  AND metadata ->> 'decision.id' = sqlc.arg('decision_id')::text
  AND metadata ->> 'decision.owner_id' = sqlc.arg('owner_id')::text
  AND metadata ->> 'decision.state' = 'pending'
  AND COALESCE(metadata ->> 'decision.review_state', '') <> 'pending'
  AND (SELECT count(*) FROM jsonb_object_keys(metadata || sqlc.arg('patch')::jsonb)) <= 50
RETURNING metadata, revision;

-- name: FailIssueDecisionReview :one
UPDATE issue SET metadata = metadata || sqlc.arg('patch')::jsonb,
  revision = revision + 1, updated_at = now(),
  last_activity_at = GREATEST(COALESCE(last_activity_at, updated_at), now())
WHERE id = sqlc.arg('id') AND workspace_id = sqlc.arg('workspace_id')
  AND metadata ->> 'decision.id' = sqlc.arg('decision_id')::text
  AND metadata ->> 'decision.state' = 'pending'
  AND metadata ->> 'decision.review_state' = 'pending'
  AND metadata ->> 'decision.review_id' = sqlc.arg('review_id')::text
RETURNING metadata, revision;

-- name: CompleteIssueDecisionReview :one
UPDATE issue SET metadata = metadata || sqlc.arg('patch')::jsonb,
  revision = revision + 1, updated_at = now(),
  last_activity_at = GREATEST(COALESCE(last_activity_at, updated_at), now())
WHERE id = sqlc.arg('id') AND workspace_id = sqlc.arg('workspace_id')
  AND metadata ->> 'decision.id' = sqlc.arg('decision_id')::text
  AND metadata ->> 'decision.state' = 'pending'
  AND metadata ->> 'decision.review_state' = 'pending'
  AND metadata ->> 'decision.reviewer_agent_id' = sqlc.arg('reviewer_agent_id')::text
  AND metadata ->> 'decision.review_id' = sqlc.arg('review_id')::text
RETURNING *;

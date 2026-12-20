-- -----------------------------------------------------------------------------
-- Events.
--
-- A transaction that writes events advances the head by how many it writes and
-- numbers them up to the new head. A reader takes the events, the head and the
-- oldest index kept from one snapshot. Pruning deletes from the oldest index up
-- to the newest event past the retention, so no gap opens among those kept.
-- -----------------------------------------------------------------------------

-- name: AdvanceEventHead :one
-- The first transaction to write events makes the row.
INSERT INTO event_head (one, head) VALUES (TRUE, @count::bigint)
ON CONFLICT (one) DO UPDATE SET head = event_head.head + excluded.head
RETURNING head;

-- name: InsertEvent :exec
INSERT INTO events (
    idx, created_at, topic, namespace, job, job_version, key, task, provider, node, dispatch_id, meta, state, detail
)
VALUES (
    @idx, now(), @topic, @namespace, @job, @job_version, @key, @task, @provider, @node, @dispatch_id, @meta, @state,
    @detail
);

-- name: ListEvents :many
-- A namespace's events after an index, oldest first, narrowed by each of the
-- topics and the job that is not empty.
SELECT idx, created_at, topic, namespace, job, job_version, key, task, provider, node, dispatch_id, meta, state, detail
FROM events
WHERE idx > @after AND namespace = @namespace
  AND (cardinality(@topics::text[]) = 0 OR topic = ANY(@topics::text[]))
  AND (@job::text = '' OR job = @job::text)
ORDER BY idx
LIMIT @max_rows;

-- name: EventBounds :one
-- The head is 0 before any event is written.
WITH counter AS (SELECT COALESCE((SELECT head FROM event_head), 0)::bigint AS head)
SELECT head, COALESCE((SELECT MIN(idx) FROM events), head + 1)::bigint AS first
FROM counter;

-- name: PruneEvents :execrows
DELETE FROM events
WHERE idx <= (SELECT MAX(past.idx) FROM events past WHERE past.created_at < @before::timestamptz);

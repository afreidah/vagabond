-- -----------------------------------------------------------------------------
-- Dispatch records.
--
-- The owner's writes are conditional on its lease, owner and epoch. The lease
-- is held until the dispatch is done.
-- -----------------------------------------------------------------------------

-- name: CreateDispatch :exec
INSERT INTO dispatches (
    dispatch_id, namespace, job, job_version, state, error, created_at, ended_at,
    tasks, owner, lease_until, epoch, meta
) VALUES (
    @dispatch_id, @namespace, @job, @job_version, @state, '', @created_at, NULL,
    @tasks, @owner, @lease_until, @epoch, @meta
);

-- name: FinishDispatch :execrows
-- Records the verdict, once.
UPDATE dispatches SET state = @state, error = @error, ended_at = @ended_at
WHERE dispatch_id = @dispatch_id AND state = 'running' AND owner = @owner AND epoch = @epoch;

-- name: CloseDispatch :execrows
-- Records that every execution of the dispatch finished all its steps.
UPDATE dispatches SET done_at = @done_at
WHERE dispatch_id = @dispatch_id AND done_at IS NULL AND owner = @owner AND epoch = @epoch;

-- name: RenewDispatch :one
-- Extends the lease and returns any cancel requested since.
UPDATE dispatches SET lease_until = @lease_until
WHERE dispatch_id = @dispatch_id AND done_at IS NULL AND owner = @owner AND epoch = @epoch
RETURNING cancel_requested_at;

-- name: RequestCancel :many
-- Asks whoever holds the dispatch to cancel it; the first request stands.
-- Returns the dispatch, or no row when it is already done.
UPDATE dispatches SET cancel_requested_at = COALESCE(cancel_requested_at, @requested_at)
WHERE dispatch_id = @dispatch_id AND done_at IS NULL
RETURNING *;

-- name: ClaimDispatches :many
-- Takes every open dispatch whose lease lapsed, except the caller's own, under
-- the next epoch. One statement, so no two servers claim the same one.
UPDATE dispatches SET owner = @owner, lease_until = @lease_until, epoch = epoch + 1
WHERE done_at IS NULL AND lease_until < @now::timestamptz
  AND NOT (dispatch_id = ANY(@skip::text[]))
RETURNING *;

-- name: GetDispatch :one
SELECT * FROM dispatches WHERE dispatch_id = @dispatch_id;

-- name: ListDispatches :many
-- A namespace's most recent dispatches, newest first, narrowed by each of job
-- and state that is not empty.
SELECT * FROM dispatches
WHERE namespace = @namespace
  AND (@job::text = '' OR job = @job::text)
  AND (@state::text = '' OR state = @state::text)
ORDER BY created_at DESC, dispatch_id DESC
LIMIT @max_rows;

-- name: RunningDispatch :one
-- Whether any dispatch of a job has no verdict yet.
SELECT EXISTS (
    SELECT 1 FROM dispatches WHERE namespace = @namespace AND job = @job AND state = 'running'
);

-- name: CollectDispatches :one
-- Deletes every dispatch done before before, with its executions and their
-- output, counting the dispatches and executions. CockroachDB refuses a
-- statement in WITH that returns nothing, so each returns its rows.
WITH dispatches_gone AS (
    DELETE FROM dispatches WHERE done_at < @before
    RETURNING dispatch_id
),
executions_gone AS (
    DELETE FROM executions WHERE dispatch_id IN (SELECT dispatch_id FROM dispatches_gone)
    RETURNING id
),
output_gone AS (
    DELETE FROM execution_logs WHERE execution_id IN (SELECT id FROM executions_gone)
    RETURNING execution_id
)
SELECT
    (SELECT count(*) FROM dispatches_gone) AS dispatches,
    (SELECT count(*) FROM executions_gone) AS executions;

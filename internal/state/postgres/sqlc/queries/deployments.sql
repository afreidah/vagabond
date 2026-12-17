-- -----------------------------------------------------------------------------
-- Deployments of service jobs.
--
-- Creating one that exists already changes nothing, so a second server's
-- create returns the first one's row. A change names the state it was read in
-- and changes no row once another server has moved it on.
-- -----------------------------------------------------------------------------

-- name: CreateDeployment :one
INSERT INTO deployments (id, namespace, job, version, provider, state, endpoint, detail, created_at, updated_at)
VALUES (@id, @namespace, @job, @version, @provider, @state, '', '', @created_at, @created_at)
ON CONFLICT (namespace, job, version, provider) DO UPDATE SET id = deployments.id
RETURNING id, namespace, job, version, provider, state, endpoint, detail, created_at, updated_at;

-- name: ChangeDeployment :many
UPDATE deployments
SET state = @to_state, endpoint = @endpoint, detail = @detail, updated_at = @updated_at
WHERE id = @id AND state = @from_state
RETURNING id, namespace, job, version, provider, state, endpoint, detail, created_at, updated_at;

-- name: ListDeployments :many
SELECT id, namespace, job, version, provider, state, endpoint, detail, created_at, updated_at
FROM deployments
ORDER BY namespace, job, version, provider;

-- name: DeleteDeployment :many
DELETE FROM deployments
WHERE id = @id
RETURNING id, namespace, job, version, provider, state, endpoint, detail, created_at, updated_at;

-- -----------------------------------------------------------------------------
-- Providers and agent nodes turned off through the API.
--
-- Disabling what is already disabled keeps the time and name of the first
-- disable. A drain's deadline replaces any earlier one, and a disable without
-- one keeps the deadline already set.
-- -----------------------------------------------------------------------------

-- name: Disable :exec
INSERT INTO disabled (kind, name, disabled_at, disabled_by, drain_deadline)
VALUES (@kind, @name, @disabled_at, @disabled_by, @drain_deadline)
ON CONFLICT (kind, name) DO UPDATE
SET drain_deadline = COALESCE(excluded.drain_deadline, disabled.drain_deadline);

-- name: Enable :exec
DELETE FROM disabled
WHERE kind = @kind AND name = @name;

-- name: ListDisabled :many
SELECT kind, name, disabled_at, disabled_by, drain_deadline
FROM disabled;

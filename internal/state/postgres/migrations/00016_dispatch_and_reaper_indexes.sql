-- Indexes for listing one dispatch's executions and for the reaper's select of
-- old reservations.
--
-- executions_dispatch serves every read of a dispatch and every resume, in the
-- order its executions were created. quota_reservations_created lets the
-- reaper's locking select read only the rows past its cutoff, so inside its
-- serializable pass it locks a range of the index instead of the whole table.
--
-- Outside a transaction, as 00015 is, so CockroachDB applies each schema
-- change on its own.

-- +goose NO TRANSACTION

-- +goose Up
CREATE INDEX executions_dispatch ON executions (dispatch_id, created_at);

CREATE INDEX quota_reservations_created ON quota_reservations (created_at);

-- +goose Down
DROP INDEX quota_reservations_created;

DROP INDEX executions_dispatch;

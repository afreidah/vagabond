-- Each dispatch's metadata, and an index listing a job's dispatches.
--
-- meta is the JSON object of strings the run was given, '{}' for one given
-- none and for every run recorded before it was kept. dispatches_job lists a
-- job's dispatches newest first.
--
-- Outside a transaction, as 00014 is, so CockroachDB applies each schema
-- change on its own.

-- +goose NO TRANSACTION

-- +goose Up
ALTER TABLE dispatches ADD COLUMN meta JSONB NOT NULL DEFAULT '{}';

CREATE INDEX dispatches_job ON dispatches (namespace, job, created_at);

-- +goose Down
DROP INDEX dispatches_job;

ALTER TABLE dispatches DROP COLUMN meta;

-- What each event's run is and where it runs.
--
-- task, node and dispatch_id are an execution event's task, agent node and
-- run, '' for every other event and for events written before them. meta is
-- the JSON object of strings a run was given, on the event of its start only,
-- '{}' otherwise.
--
-- Outside a transaction, as 00020 is, so CockroachDB applies each schema
-- change on its own.

-- +goose NO TRANSACTION

-- +goose Up
ALTER TABLE events ADD COLUMN task TEXT NOT NULL DEFAULT '';

ALTER TABLE events ADD COLUMN node TEXT NOT NULL DEFAULT '';

ALTER TABLE events ADD COLUMN dispatch_id TEXT NOT NULL DEFAULT '';

ALTER TABLE events ADD COLUMN meta JSONB NOT NULL DEFAULT '{}';

-- +goose Down
ALTER TABLE events DROP COLUMN meta;

ALTER TABLE events DROP COLUMN dispatch_id;

ALTER TABLE events DROP COLUMN node;

ALTER TABLE events DROP COLUMN task;

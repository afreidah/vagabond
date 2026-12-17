-- Events, one per change to a job, dispatch, execution or deployment.
--
-- event_head holds the one counter every transaction that writes events
-- advances, made by the first of them, so a transaction numbers its events
-- only after the one before it committed: indexes follow commit order without
-- gaps. events is pruned from the oldest index up, so the indexes kept stay
-- without gaps too.
--
-- Outside a transaction, as 00018 is, so CockroachDB applies each schema change
-- on its own.

-- +goose NO TRANSACTION

-- +goose Up
CREATE TABLE events (
    idx         BIGINT      PRIMARY KEY,
    created_at  TIMESTAMPTZ NOT NULL,
    topic       TEXT        NOT NULL,
    namespace   TEXT        NOT NULL,
    job         TEXT        NOT NULL,
    job_version BIGINT      NOT NULL,
    key         TEXT        NOT NULL,
    provider    TEXT        NOT NULL,
    state       TEXT        NOT NULL,
    detail      TEXT        NOT NULL
);

CREATE INDEX events_created_at ON events (created_at);

CREATE TABLE event_head (
    one  BOOLEAN PRIMARY KEY DEFAULT TRUE CHECK (one),
    head BIGINT  NOT NULL
);

-- +goose Down
DROP TABLE event_head;

DROP TABLE events;

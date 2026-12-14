-- Service jobs and their deployments.
--
-- jobs.service is whether the current version is a service, so the deployer
-- lists service jobs without reading every job's source. A deployments row is
-- one version of a service job on one provider; id is the deployment's name on
-- the platform, and the unique key keeps two servers from deploying the same
-- version to the same provider twice.
--
-- Outside a transaction, as 00017 is, so CockroachDB applies each schema change
-- on its own.

-- +goose NO TRANSACTION

-- +goose Up
ALTER TABLE jobs ADD COLUMN service BOOLEAN NOT NULL DEFAULT FALSE;

CREATE TABLE deployments (
    id         TEXT        PRIMARY KEY,
    namespace  TEXT        NOT NULL,
    job        TEXT        NOT NULL,
    version    BIGINT      NOT NULL,
    provider   TEXT        NOT NULL,
    state      TEXT        NOT NULL,
    endpoint   TEXT        NOT NULL,
    detail     TEXT        NOT NULL,
    created_at TIMESTAMPTZ NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL,
    UNIQUE (namespace, job, version, provider)
);

-- +goose Down
DROP TABLE deployments;

ALTER TABLE jobs DROP COLUMN service;

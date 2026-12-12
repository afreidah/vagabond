-- Agent nodes turned off through the API, beside providers.
--
-- disabled_providers becomes disabled, keyed by kind and name, so a node and
-- a provider may share a name. kind is 'provider' or 'node'; existing rows are
-- providers. drain_deadline is set when a node is drained: workloads still
-- running on it then are stopped.
--
-- Outside a transaction, as 00002 is: CockroachDB refuses a primary key change
-- in the same transaction as the column it adds.

-- +goose NO TRANSACTION

-- +goose Up
ALTER TABLE disabled_providers ADD COLUMN kind TEXT NOT NULL DEFAULT 'provider';

ALTER TABLE disabled_providers ADD COLUMN drain_deadline TIMESTAMPTZ;

ALTER TABLE disabled_providers
    DROP CONSTRAINT disabled_providers_pkey,
    ADD CONSTRAINT disabled_pkey PRIMARY KEY (kind, name);

ALTER TABLE disabled_providers ALTER COLUMN kind DROP DEFAULT;

ALTER TABLE disabled_providers RENAME TO disabled;

-- +goose Down
DELETE FROM disabled WHERE kind <> 'provider';

ALTER TABLE disabled RENAME TO disabled_providers;

ALTER TABLE disabled_providers
    DROP CONSTRAINT disabled_pkey,
    ADD CONSTRAINT disabled_providers_pkey PRIMARY KEY (name);

ALTER TABLE disabled_providers DROP COLUMN drain_deadline;

ALTER TABLE disabled_providers DROP COLUMN kind;

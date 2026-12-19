-- The changes job plugins made to each registered version.
--
-- job_versions.patches is a JSON array of {"plugin", "ops"} objects, each ops
-- an RFC 6902 JSON patch, applied in order after the version's source is
-- parsed, so the source stays as it was sent. Text rather than JSONB, so the
-- patches read back byte for byte as written. Versions registered before this
-- migration have none.
--
-- Outside a transaction, as 00019 is, so CockroachDB applies the schema change
-- on its own.

-- +goose NO TRANSACTION

-- +goose Up
ALTER TABLE job_versions ADD COLUMN patches TEXT NOT NULL DEFAULT '[]';

-- +goose Down
ALTER TABLE job_versions DROP COLUMN patches;

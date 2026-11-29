-- The server's identity signing keys, shared by every server.
--
-- A row is one RSA key: its ID, when a server made it, and its private key as
-- PKCS#8 DER, stored unencrypted. The table holds a handful of rows, so
-- listing them newest first needs no index.
--
-- Outside a transaction, as 00013 is, so CockroachDB applies the schema change
-- on its own.

-- +goose NO TRANSACTION

-- +goose Up
CREATE TABLE signing_keys (
    id          TEXT        PRIMARY KEY,
    created_at  TIMESTAMPTZ NOT NULL,
    private_key BYTEA       NOT NULL
);

-- +goose Down
DROP TABLE signing_keys;

-- -----------------------------------------------------------------------------
-- The server's identity signing keys.
--
-- A rotation asks SigningKeySince and inserts only when it is false, both in
-- one serializable transaction, so servers rotating at once store one key.
-- -----------------------------------------------------------------------------

-- name: SigningKeySince :one
SELECT EXISTS (
    SELECT 1 FROM signing_keys
    WHERE created_at >= @after
);

-- name: InsertSigningKey :exec
INSERT INTO signing_keys (id, created_at, private_key)
VALUES (@id, @created_at, @private_key);

-- name: ListSigningKeys :many
SELECT id, created_at, private_key
FROM signing_keys
ORDER BY created_at DESC;

-- name: DeleteSigningKey :exec
DELETE FROM signing_keys
WHERE id = @id;

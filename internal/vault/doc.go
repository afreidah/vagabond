// Package vault is the server's Vault client: it logs a task in with the
// identity the server signed for it, reads secrets as that login, and revokes
// the login when the task's templates are rendered.
//
// The client is configured from the server's vault block alone. The
// hashicorp/vault/api library reads a token, a namespace and headers from
// VAULT_* variables whatever its configuration says; each is cleared, so the
// server's own environment never decides what a task can read.
package vault

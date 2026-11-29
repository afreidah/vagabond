// Package identity is the server's workload identity: the RSA keys it signs
// with, kept in the store so every server shares them and rotated on a
// schedule, the short-lived token it signs for a task at submit, and the
// public keys Vault verifies those tokens against.
//
// A server signs only with a key older than RefreshEvery, how often every
// server reads the keys, so any server Vault asks for the key set already
// publishes the key a token names.
package identity

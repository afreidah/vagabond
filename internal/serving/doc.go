// Package serving is how Vagabond's listeners serve: the API and the
// telemetry endpoint run and drain their HTTP servers the same way, and the
// API, agent and peer listeners limit each client's connections.
//
// A limited listener closes a connection from a client that already holds
// too many as it is accepted, before a goroutine or a TLS handshake is spent
// on it, so one leaking client cannot use up the server's file descriptors or
// memory.
package serving

// -------------------------------------------------------------------------------
// Store Errors and Records
//
// Author: Alex Freidah
//
// Errors and records that both stores return, Postgres and memory. They live
// here so the server and admission can use them without importing either
// store.
// -------------------------------------------------------------------------------

package state

import (
	"errors"
	"time"
)

// ErrUnavailable reports a store that could not be reached. Nothing was
// written; the same call may succeed once the store is back.
var ErrUnavailable = errors.New("the store is unreachable")

// Kind is what an operator can turn off through the API.
type Kind string

// The kinds an operator can turn off: a provider, or an agent node.
const (
	KindProvider Kind = "provider"
	KindNode     Kind = "node"
)

// Ref names one thing an operator can turn off. A provider and a node may
// share a name and stay apart.
type Ref struct {
	Kind Kind
	Name string
}

// Disabled records that an operator turned a provider or a node off through
// the API. At is when. By is the name of their token or, on a server without
// tokens, the common name on their client certificate, empty when they
// presented neither. Deadline is a node's drain: workloads still running on it
// then are stopped. It is zero for a provider, and for a node turned off
// without a drain.
type Disabled struct {
	At       time.Time
	By       string
	Deadline time.Time
}

// SigningKey is one of the server's identity signing keys: its ID, when it was
// made, and its private key as PKCS#8 DER.
type SigningKey struct {
	ID      string
	Created time.Time
	Private []byte
}

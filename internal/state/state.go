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

// Disabled records that an operator turned a provider off through the API. At
// is when. By is the name of their token or, on a server without tokens, the
// common name on their client certificate, empty when they presented neither.
type Disabled struct {
	At time.Time
	By string
}

// SigningKey is one of the server's identity signing keys: its ID, when it was
// made, and its private key as PKCS#8 DER.
type SigningKey struct {
	ID      string
	Created time.Time
	Private []byte
}

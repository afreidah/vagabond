// -------------------------------------------------------------------------------
// Signing Keyring
//
// Author: Alex Freidah
//
// The keys a server signs workload identities with, read from the store on a
// schedule: a new one is stored when the newest is due, one a newer key
// replaced long enough ago is deleted, and the rest are held parsed in memory
// to sign with and to publish.
// -------------------------------------------------------------------------------

package identity

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"

	"github.com/afreidah/vagabond/internal/state"
)

// -------------------------------------------------------------------------
// CONSTANTS
// -------------------------------------------------------------------------

// How keys age. A key is replaced after RotateAfter. Every server reads the
// keys each RefreshEvery, so a key signs only once that old. A replaced key
// stays published retireAfter, longer than any token it signed lives, which is
// job.MaxIdentityTTL at most.
const (
	RotateAfter  = 30 * 24 * time.Hour
	RefreshEvery = 10 * time.Minute
	retireAfter  = 24 * time.Hour
)

// Algorithm is what every token is signed with, and every published key
// verifies.
const Algorithm = jose.RS256

// keyBits is each key's RSA size.
const keyBits = 2048

// ErrNoKey reports a keyring that has not read a key yet, so nothing can be
// signed or published.
var ErrNoKey = errors.New("no signing key has been read yet")

// -------------------------------------------------------------------------
// TYPES
// -------------------------------------------------------------------------

// Store is where the keys are kept, shared by every server: listed newest
// first, stored only when none is newer than a cutoff, and deleted by ID.
type Store interface {
	SigningKeys(ctx context.Context) ([]state.SigningKey, error)
	RotateSigningKey(ctx context.Context, key state.SigningKey, after time.Time) (bool, error)
	DeleteSigningKey(ctx context.Context, id string) error
}

// Workload is who a token says a task is: its namespace, job, task, and the
// execution or service instance it runs as.
type Workload struct {
	Namespace string `json:"vagabond_namespace"`
	Job       string `json:"vagabond_job"`
	Task      string `json:"vagabond_task"`
	Execution string `json:"vagabond_execution"`
}

// key is one stored key, parsed.
type key struct {
	id      string
	created time.Time
	private *rsa.PrivateKey
}

// Keyring holds the keys last read from store, newest first, and the issuer
// its tokens name, empty for none. Its methods are safe to call at once.
type Keyring struct {
	store  Store
	issuer string
	now    func() time.Time

	mu   sync.RWMutex
	keys []key
}

// New returns a keyring over store that has read nothing yet, its tokens
// naming issuer, reading the time from now. Refresh fills it.
func New(store Store, issuer string, now func() time.Time) *Keyring {
	return &Keyring{store: store, issuer: issuer, now: now}
}

// -------------------------------------------------------------------------
// REFRESH
// -------------------------------------------------------------------------

// Refresh reads the keys, storing a new one first when every key is older than
// RotateAfter, and deletes each key a newer one replaced more than
// retireAfter ago. A failure keeps the keys last read.
func (k *Keyring) Refresh(ctx context.Context) error {
	now := k.now()

	stored, err := k.store.SigningKeys(ctx)
	if err != nil {
		return fmt.Errorf("reading the signing keys: %w", err)
	}

	// Servers rotating together store one key between them
	if len(stored) == 0 || now.Sub(stored[0].Created) > RotateAfter {
		if stored, err = k.rotate(ctx, now); err != nil {
			return err
		}
	}

	keys, err := parse(stored)
	if err != nil {
		return err
	}

	// Everything older than a key in use for retireAfter has signed its last token
	for i := 1; i < len(keys); i++ {
		if now.Sub(keys[i-1].created) <= retireAfter {
			continue
		}

		for _, old := range keys[i:] {
			if err := k.store.DeleteSigningKey(ctx, old.id); err != nil {
				return fmt.Errorf("deleting signing key %s: %w", old.id, err)
			}
		}

		keys = keys[:i]

		break
	}

	k.mu.Lock()
	k.keys = keys
	k.mu.Unlock()

	return nil
}

// rotate stores a new key made at now unless another server stored one first,
// and returns the keys as they then stand.
func (k *Keyring) rotate(ctx context.Context, now time.Time) ([]state.SigningKey, error) {
	fresh, err := generate(now)
	if err != nil {
		return nil, err
	}

	if _, err := k.store.RotateSigningKey(ctx, fresh, now.Add(-RotateAfter)); err != nil {
		return nil, fmt.Errorf("storing a new signing key: %w", err)
	}

	stored, err := k.store.SigningKeys(ctx)
	if err != nil {
		return nil, fmt.Errorf("reading the signing keys: %w", err)
	}

	return stored, nil
}

// -------------------------------------------------------------------------
// SIGNING AND PUBLISHING
// -------------------------------------------------------------------------

// Sign returns a token naming the workload w, for the audiences in aud, living
// ttl. It is signed with the newest key older than RefreshEvery, which every
// server already publishes, or the oldest key when none is that old, as in a
// store just made.
func (k *Keyring) Sign(w Workload, aud []string, ttl time.Duration) (string, error) {
	now := k.now()

	k.mu.RLock()
	signing, ok := k.signing(now)
	k.mu.RUnlock()

	if !ok {
		return "", ErrNoKey
	}

	signer, err := jose.NewSigner(jose.SigningKey{
		Algorithm: Algorithm,
		Key:       jose.JSONWebKey{Key: signing.private, KeyID: signing.id},
	}, (&jose.SignerOptions{}).WithType("JWT"))
	if err != nil {
		return "", fmt.Errorf("preparing to sign: %w", err)
	}

	token, err := jwt.Signed(signer).Claims(jwt.Claims{
		Issuer:    k.issuer,
		Subject:   w.Namespace + ":" + w.Job + ":" + w.Task,
		Audience:  jwt.Audience(aud),
		IssuedAt:  jwt.NewNumericDate(now),
		NotBefore: jwt.NewNumericDate(now),
		Expiry:    jwt.NewNumericDate(now.Add(ttl)),
	}).Claims(w).Serialize()
	if err != nil {
		return "", fmt.Errorf("signing the identity of %s: %w", w.Execution, err)
	}

	return token, nil
}

// signing picks the key to sign with at now, false when none has been read.
// The caller holds the lock.
func (k *Keyring) signing(now time.Time) (key, bool) {
	if len(k.keys) == 0 {
		return key{}, false
	}

	for _, candidate := range k.keys {
		if now.Sub(candidate.created) >= RefreshEvery {
			return candidate, true
		}
	}

	return k.keys[len(k.keys)-1], true
}

// JWKS is the public half of every key read, with its ID, for whoever trusts
// the tokens to verify them against. It is ErrNoKey before the first read.
func (k *Keyring) JWKS() (jose.JSONWebKeySet, error) {
	k.mu.RLock()
	defer k.mu.RUnlock()

	if len(k.keys) == 0 {
		return jose.JSONWebKeySet{}, ErrNoKey
	}

	set := jose.JSONWebKeySet{Keys: make([]jose.JSONWebKey, 0, len(k.keys))}

	for _, published := range k.keys {
		set.Keys = append(set.Keys, jose.JSONWebKey{
			Key:       &published.private.PublicKey,
			KeyID:     published.id,
			Algorithm: string(Algorithm),
			Use:       "sig",
		})
	}

	return set, nil
}

// -------------------------------------------------------------------------
// HELPERS
// -------------------------------------------------------------------------

// generate makes a key created at now, named by its public key's RFC 7638
// thumbprint, so its ID needs no source of its own.
func generate(now time.Time) (state.SigningKey, error) {
	private, err := rsa.GenerateKey(rand.Reader, keyBits)
	if err != nil {
		return state.SigningKey{}, fmt.Errorf("generating a signing key: %w", err)
	}

	der, err := x509.MarshalPKCS8PrivateKey(private)
	if err != nil {
		return state.SigningKey{}, fmt.Errorf("encoding a signing key: %w", err)
	}

	public := jose.JSONWebKey{Key: &private.PublicKey}

	thumbprint, err := public.Thumbprint(crypto.SHA256)
	if err != nil {
		return state.SigningKey{}, fmt.Errorf("naming a signing key: %w", err)
	}

	return state.SigningKey{ID: base64.RawURLEncoding.EncodeToString(thumbprint), Created: now, Private: der}, nil
}

// parse turns stored keys into signing keys, refusing one that is not an RSA
// key in PKCS#8, since a server must never publish a key it cannot sign with.
func parse(stored []state.SigningKey) ([]key, error) {
	keys := make([]key, 0, len(stored))

	for _, s := range stored {
		parsed, err := x509.ParsePKCS8PrivateKey(s.Private)
		if err != nil {
			return nil, fmt.Errorf("signing key %s: %w", s.ID, err)
		}

		private, ok := parsed.(*rsa.PrivateKey)
		if !ok {
			return nil, fmt.Errorf("signing key %s is not an RSA key", s.ID)
		}

		keys = append(keys, key{id: s.ID, created: s.Created, private: private})
	}

	return keys, nil
}

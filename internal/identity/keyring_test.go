// -------------------------------------------------------------------------------
// Signing Keyring Tests
//
// Author: Alex Freidah
//
// Against the memory store and a clock the tests move: the first refresh makes
// a key, a token verifies against what is published and carries the issuer,
// audiences and lifetime asked for, rotation waits a refresh before signing
// with the new key, a replaced key is retired only after every token it signed
// expired, and a failed read keeps the keys already read.
// -------------------------------------------------------------------------------

package identity

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"

	"github.com/afreidah/vagabond/internal/job"
	"github.com/afreidah/vagabond/internal/state"
	"github.com/afreidah/vagabond/internal/state/memory"
)

// -------------------------------------------------------------------------
// FIXTURES
// -------------------------------------------------------------------------

// start is when every test's clock begins.
var start = time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)

// issuer is what the tests' tokens name as their issuer.
const issuer = "https://vagabond.example.com"

// audience is who the tests' tokens are for, where the audience is not what a
// test checks.
var audience = []string{"vault.io"}

// clock is a time a test moves forward.
type clock struct {
	mu  sync.Mutex
	now time.Time
}

// Now returns the clock's time.
func (c *clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()

	return c.now
}

// advance moves the clock forward by d.
func (c *clock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.now = c.now.Add(d)
}

// refreshed is a keyring over store, refreshed once at the clock's time.
func refreshed(t *testing.T, store Store, c *clock) *Keyring {
	t.Helper()

	k := New(store, issuer, c.Now)
	if err := k.Refresh(t.Context()); err != nil {
		t.Fatalf("Refresh() = %v", err)
	}

	return k
}

// published is the IDs of the keys the keyring publishes.
func published(t *testing.T, k *Keyring) []string {
	t.Helper()

	set, err := k.JWKS()
	if err != nil {
		t.Fatalf("JWKS() = %v", err)
	}

	ids := make([]string, 0, len(set.Keys))
	for i := range set.Keys {
		ids = append(ids, set.Keys[i].KeyID)
	}

	return ids
}

// verified parses token, checks its signature against the keyring's published
// keys, and returns its claims and the ID of the key that signed it.
func verified(t *testing.T, k *Keyring, token string) (jwt.Claims, Workload, string) {
	t.Helper()

	parsed, err := jwt.ParseSigned(token, []jose.SignatureAlgorithm{jose.RS256})
	if err != nil {
		t.Fatalf("ParseSigned() = %v", err)
	}

	set, _ := k.JWKS()
	kid := parsed.Headers[0].KeyID

	keys := set.Key(kid)
	if len(keys) != 1 {
		t.Fatalf("token names key %q, which is not published once", kid)
	}

	var (
		standard jwt.Claims
		task     Workload
	)

	if err := parsed.Claims(keys[0].Key, &standard, &task); err != nil {
		t.Fatalf("Claims() = %v", err)
	}

	return standard, task, kid
}

// failing is a store whose reads fail.
type failing struct {
	Store
}

// SigningKeys fails.
func (failing) SigningKeys(context.Context) ([]state.SigningKey, error) {
	return nil, state.ErrUnavailable
}

// unwritable is a store whose reads answer and whose writes fail.
type unwritable struct {
	Store
}

// RotateSigningKey fails.
func (unwritable) RotateSigningKey(context.Context, state.SigningKey, time.Time) (bool, error) {
	return false, state.ErrUnavailable
}

// -------------------------------------------------------------------------
// SIGNING
// -------------------------------------------------------------------------

// The first refresh of an empty store makes a key, which signs at once, and the
// token carries the workload, its subject, the issuer and every audience asked
// for, and expires after the ttl asked for.
func TestKeyring_SignsWithTheFirstKey(t *testing.T) {
	t.Parallel()

	c := &clock{now: start}
	k := refreshed(t, memory.NewSigningKeys(), c)
	w := Workload{Namespace: "ci", Job: "build", Task: "compile", Execution: "exec-1"}

	token, err := k.Sign(w, []string{"vault.io", "sts.amazonaws.com"}, time.Hour)
	if err != nil {
		t.Fatalf("Sign() = %v", err)
	}

	standard, task, _ := verified(t, k, token)

	if task != w {
		t.Errorf("workload = %+v, want %+v", task, w)
	}

	if standard.Subject != "ci:build:compile" || standard.Issuer != issuer {
		t.Errorf("subject = %q, issuer = %q", standard.Subject, standard.Issuer)
	}

	if !standard.Audience.Contains("vault.io") || !standard.Audience.Contains("sts.amazonaws.com") {
		t.Errorf("audience = %v, want both asked for", standard.Audience)
	}

	if err := standard.ValidateWithLeeway(jwt.Expected{Time: start.Add(time.Hour - time.Second)}, 0); err != nil {
		t.Errorf("a token inside its ttl validates as %v", err)
	}

	if err := standard.ValidateWithLeeway(jwt.Expected{Time: start.Add(time.Hour + time.Second)}, 0); !errors.Is(err, jwt.ErrExpired) {
		t.Errorf("a token past its ttl validates as %v, want expired", err)
	}
}

// A keyring with no issuer signs tokens that name none.
func TestKeyring_NoIssuer(t *testing.T) {
	t.Parallel()

	k := New(memory.NewSigningKeys(), "", (&clock{now: start}).Now)
	if err := k.Refresh(t.Context()); err != nil {
		t.Fatalf("Refresh() = %v", err)
	}

	token, err := k.Sign(Workload{}, audience, time.Minute)
	if err != nil {
		t.Fatalf("Sign() = %v", err)
	}

	if standard, _, _ := verified(t, k, token); standard.Issuer != "" {
		t.Errorf("issuer = %q, want none", standard.Issuer)
	}
}

// A replaced key stays published until every token it could have signed has
// expired: it signs until the new key is a refresh old, then tokens live at
// most job.MaxIdentityTTL.
func TestKeyring_OutlivesEveryToken(t *testing.T) {
	t.Parallel()

	if retireAfter <= RefreshEvery+job.MaxIdentityTTL {
		t.Errorf("retireAfter %s is not longer than a refresh and the longest token, %s", retireAfter, RefreshEvery+job.MaxIdentityTTL)
	}
}

// Nothing is signed or published before the first refresh.
func TestKeyring_NoKeyBeforeRefresh(t *testing.T) {
	t.Parallel()

	k := New(memory.NewSigningKeys(), "", time.Now)

	if _, err := k.Sign(Workload{}, audience, time.Minute); !errors.Is(err, ErrNoKey) {
		t.Errorf("Sign() = %v, want ErrNoKey", err)
	}

	if _, err := k.JWKS(); !errors.Is(err, ErrNoKey) {
		t.Errorf("JWKS() = %v, want ErrNoKey", err)
	}
}

// -------------------------------------------------------------------------
// ROTATION
// -------------------------------------------------------------------------

// A due key is replaced, but the old one signs until the new one is a refresh
// old, and stays published until the new one has signed for a day.
func TestKeyring_Rotates(t *testing.T) {
	t.Parallel()

	c := &clock{now: start}
	store := memory.NewSigningKeys()
	k := refreshed(t, store, c)
	first := published(t, k)

	// Exactly RotateAfter old is not yet due
	c.advance(RotateAfter)

	if err := k.Refresh(t.Context()); err != nil || len(published(t, k)) != 1 {
		t.Fatalf("Refresh() at RotateAfter = %v, published %v; want no rotation", err, published(t, k))
	}

	c.advance(time.Minute)

	if err := k.Refresh(t.Context()); err != nil {
		t.Fatalf("Refresh() = %v", err)
	}

	both := published(t, k)
	if len(both) != 2 || both[1] != first[0] {
		t.Fatalf("published after rotation = %v, want a new key and %v", both, first)
	}

	token, _ := k.Sign(Workload{}, audience, time.Minute)
	if _, _, kid := verified(t, k, token); kid != first[0] {
		t.Errorf("signed just after rotation with %s, want the old key %s", kid, first[0])
	}

	c.advance(RefreshEvery)

	token, _ = k.Sign(Workload{}, audience, time.Minute)
	if _, _, kid := verified(t, k, token); kid != both[0] {
		t.Errorf("signed a refresh after rotation with %s, want the new key %s", kid, both[0])
	}

	c.advance(retireAfter)

	if err := k.Refresh(t.Context()); err != nil {
		t.Fatalf("Refresh() = %v", err)
	}

	stored, _ := store.SigningKeys(t.Context())
	if got := published(t, k); !slices.Equal(got, both[:1]) || len(stored) != 1 {
		t.Errorf("published a day later = %v with %d stored, want only %v", got, len(stored), both[:1])
	}
}

// Servers refreshing a store at once store one key between them.
func TestKeyring_ServersRotateOnce(t *testing.T) {
	t.Parallel()

	c := &clock{now: start}
	store := memory.NewSigningKeys()

	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			if err := New(store, issuer, c.Now).Refresh(t.Context()); err != nil {
				t.Errorf("Refresh() = %v", err)
			}
		})
	}

	wg.Wait()

	if stored, _ := store.SigningKeys(t.Context()); len(stored) != 1 {
		t.Errorf("%d keys stored, want one", len(stored))
	}
}

// -------------------------------------------------------------------------
// FAILURES
// -------------------------------------------------------------------------

// A failed read keeps the keys last read, so signing goes on through a store
// outage.
func TestKeyring_KeepsKeysThroughAFailedRead(t *testing.T) {
	t.Parallel()

	c := &clock{now: start}
	store := memory.NewSigningKeys()
	k := refreshed(t, store, c)

	k.store = failing{Store: store}

	if err := k.Refresh(t.Context()); !errors.Is(err, state.ErrUnavailable) {
		t.Fatalf("Refresh() = %v, want the store's failure", err)
	}

	if _, err := k.Sign(Workload{}, audience, time.Minute); err != nil {
		t.Errorf("Sign() after a failed read = %v, want the key last read", err)
	}
}

// A rotation the store refuses fails the refresh, and there is still nothing
// to sign with.
func TestKeyring_RotationTheStoreRefuses(t *testing.T) {
	t.Parallel()

	k := New(unwritable{Store: memory.NewSigningKeys()}, issuer, (&clock{now: start}).Now)

	if err := k.Refresh(t.Context()); !errors.Is(err, state.ErrUnavailable) {
		t.Fatalf("Refresh() = %v, want the store's failure", err)
	}

	if _, err := k.Sign(Workload{}, audience, time.Minute); !errors.Is(err, ErrNoKey) {
		t.Errorf("Sign() = %v, want ErrNoKey", err)
	}
}

// A stored key that is not an RSA key in PKCS#8 fails the refresh, so it is
// never published.
func TestKeyring_RefusesAnUnreadableKey(t *testing.T) {
	t.Parallel()

	store := memory.NewSigningKeys()
	if _, err := store.RotateSigningKey(t.Context(), state.SigningKey{ID: "bad", Created: start, Private: []byte("junk")}, start.Add(-time.Hour)); err != nil {
		t.Fatalf("RotateSigningKey() = %v", err)
	}

	if err := New(store, issuer, (&clock{now: start}).Now).Refresh(t.Context()); err == nil {
		t.Error("Refresh() over a key that does not parse succeeded")
	}
}

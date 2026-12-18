package identity

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/sqlwarden/internal/platform/invalidate"
)

type cacheHarness struct {
	lookup *adminLookup
	bus    *invalidate.Memory
	now    time.Time
	cache  *cachedInstanceAdmins
}

func newCacheHarness() *cacheHarness {
	h := &cacheHarness{
		lookup: &adminLookup{admins: map[int64]bool{1: true}},
		bus:    invalidate.NewMemory(nil),
		now:    time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC),
	}
	h.cache = newCachedInstanceAdmins(h.lookup, h.bus, func() time.Time { return h.now })
	return h
}

func (h *cacheHarness) check(t *testing.T, accountID int64, want bool, wantCalls int) {
	t.Helper()
	got, err := h.cache.IsInstanceAdmin(context.Background(), accountID)
	if err != nil || got != want || h.lookup.calls != wantCalls {
		t.Fatalf("IsInstanceAdmin(%d) = %v err=%v calls=%d, want %v calls=%d", accountID, got, err, h.lookup.calls, want, wantCalls)
	}
}

func TestCachedInstanceAdminsServesRepeatsFromCache(t *testing.T) {
	h := newCacheHarness()
	h.check(t, 1, true, 1)
	h.check(t, 1, true, 1)
	h.check(t, 2, false, 2)
	h.check(t, 2, false, 2)
}

func TestCachedInstanceAdminsExpiresAfterTTL(t *testing.T) {
	h := newCacheHarness()
	h.check(t, 1, true, 1)
	delete(h.lookup.admins, 1)
	h.now = h.now.Add(instanceAdminCacheTTL)
	h.check(t, 1, false, 2)
}

func TestCachedInstanceAdminsDropsInvalidatedAccount(t *testing.T) {
	h := newCacheHarness()
	h.check(t, 1, true, 1)
	h.check(t, 2, false, 2)
	delete(h.lookup.admins, 1)
	if err := h.bus.Publish(context.Background(), invalidate.TopicInstanceAdmin, InstanceAdminKey(1)); err != nil {
		t.Fatal(err)
	}
	h.check(t, 1, false, 3)
	h.check(t, 2, false, 3)
}

func TestCachedInstanceAdminsUnparseableKeyClearsEverything(t *testing.T) {
	h := newCacheHarness()
	h.check(t, 1, true, 1)
	h.check(t, 2, false, 2)
	if err := h.bus.Publish(context.Background(), invalidate.TopicInstanceAdmin, "all"); err != nil {
		t.Fatal(err)
	}
	h.check(t, 1, true, 3)
	h.check(t, 2, false, 4)
}

func TestCachedInstanceAdminsDoesNotCacheErrors(t *testing.T) {
	h := newCacheHarness()
	h.lookup.err = errors.New("store unavailable")
	if _, err := h.cache.IsInstanceAdmin(context.Background(), 1); err == nil {
		t.Fatal("lookup error was swallowed")
	}
	h.lookup.err = nil
	h.check(t, 1, true, 2)
}

type invalidatingLookup struct {
	next  InstanceAdminLookup
	cache **cachedInstanceAdmins
}

func (l invalidatingLookup) IsInstanceAdmin(ctx context.Context, accountID int64) (bool, error) {
	admin, err := l.next.IsInstanceAdmin(ctx, accountID)
	(*l.cache).invalidate(InstanceAdminKey(accountID))
	return admin, err
}

func TestCachedInstanceAdminsDiscardsAnswerRacingAnInvalidation(t *testing.T) {
	lookup := &adminLookup{admins: map[int64]bool{1: true}}
	var cache *cachedInstanceAdmins
	cache = newCachedInstanceAdmins(invalidatingLookup{next: lookup, cache: &cache}, invalidate.NewMemory(nil), time.Now)
	for range 2 {
		if _, err := cache.IsInstanceAdmin(context.Background(), 1); err != nil {
			t.Fatal(err)
		}
	}
	if lookup.calls != 2 {
		t.Fatalf("store calls = %d, want 2", lookup.calls)
	}
}

package identity

import (
	"context"
	"strconv"
	"sync"
	"time"

	"github.com/sqlwarden/internal/platform/invalidate"
)

// instanceAdminCacheTTL bounds how long a cached flag survives a lost
// invalidation message, so a demotion reaches every process within it.
const instanceAdminCacheTTL = 15 * time.Second

// InstanceAdminKey is the key published on invalidate.TopicInstanceAdmin for
// an account whose instance administrator status changed. A subscriber that
// cannot parse a key drops every cached flag.
func InstanceAdminKey(accountID int64) string {
	return strconv.FormatInt(accountID, 10)
}

type cachedAdminFlag struct {
	admin   bool
	expires time.Time
}

// cachedInstanceAdmins memoizes the per-request instance administrator lookup.
// Lookup errors are never cached, so a failed read still fails authentication.
type cachedInstanceAdmins struct {
	next InstanceAdminLookup
	now  func() time.Time
	ttl  time.Duration

	mu sync.Mutex
	// generation advances on every invalidation; a lookup that started before
	// an invalidation does not store its possibly stale answer.
	generation uint64
	entries    map[int64]cachedAdminFlag
}

func newCachedInstanceAdmins(next InstanceAdminLookup, inv invalidate.Invalidator, now func() time.Time) *cachedInstanceAdmins {
	c := &cachedInstanceAdmins{
		next:    next,
		now:     now,
		ttl:     instanceAdminCacheTTL,
		entries: map[int64]cachedAdminFlag{},
	}
	inv.Subscribe(invalidate.TopicInstanceAdmin, c.invalidate)
	return c
}

// IsInstanceAdmin implements [InstanceAdminLookup]. A result loaded while the
// cache was invalidated is returned but not stored.
func (c *cachedInstanceAdmins) IsInstanceAdmin(ctx context.Context, accountID int64) (bool, error) {
	c.mu.Lock()
	entry, ok := c.entries[accountID]
	generation := c.generation
	c.mu.Unlock()
	if ok && c.now().Before(entry.expires) {
		return entry.admin, nil
	}

	admin, err := c.next.IsInstanceAdmin(ctx, accountID)
	if err != nil {
		return false, err
	}
	c.mu.Lock()
	if c.generation == generation {
		c.entries[accountID] = cachedAdminFlag{admin: admin, expires: c.now().Add(c.ttl)}
	}
	c.mu.Unlock()
	return admin, nil
}

func (c *cachedInstanceAdmins) invalidate(key string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.generation++
	accountID, err := strconv.ParseInt(key, 10, 64)
	if err != nil {
		clear(c.entries)
		return
	}
	delete(c.entries, accountID)
}

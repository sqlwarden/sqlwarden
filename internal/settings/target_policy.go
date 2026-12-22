// Package settings owns the stored instance settings, organization runtime
// overrides, the effective settings derived from them, and the policies that
// read them.
package settings

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/sqlwarden/internal/database"
	"github.com/sqlwarden/internal/engine"
)

// ErrTargetDenied is wrapped by every TargetPolicy rejection, so callers can
// tell a policy decision apart from a failure to reach the target.
var ErrTargetDenied = errors.New("target connection denied")

// Reasons a target is refused. Each matches ErrTargetDenied.
var (
	ErrUnsupportedDriver            = fmt.Errorf("%w: unsupported driver", ErrTargetDenied)
	ErrSQLiteFileTargetDisabled     = fmt.Errorf("%w: sqlite file target connections are disabled for this instance", ErrTargetDenied)
	ErrSQLiteInMemoryTargetDisabled = fmt.Errorf("%w: sqlite in-memory target connections are disabled for this instance", ErrTargetDenied)
)

// TargetDeniedMessage returns the text shown to users for err, which wraps
// ErrTargetDenied. A denial without its own text, such as unreadable instance
// settings, reads as an unsupported database type and never exposes its cause.
func TargetDeniedMessage(err error) string {
	switch {
	case errors.Is(err, ErrSQLiteFileTargetDisabled):
		return "SQLite file connections are disabled for this instance."
	case errors.Is(err, ErrSQLiteInMemoryTargetDisabled):
		return "In-memory SQLite connections are disabled for this instance."
	default:
		return "This database type is not supported."
	}
}

// InstanceSettingsStore reads the singleton instance settings row.
type InstanceSettingsStore interface {
	// GetInstanceSettings returns the stored settings, or false when none have
	// been saved.
	GetInstanceSettings(ctx context.Context) (database.InstanceSettings, bool, error)
}

// TargetPolicy enforces the server-side policy for user-supplied database
// targets. Driver registration alone is not enough because some registered
// drivers, such as SQLite, may expose host-local resources.
type TargetPolicy struct {
	store InstanceSettingsStore
}

// NewTargetPolicy returns a policy that reads the settings from store on every
// check, so changes apply at once.
func NewTargetPolicy(store InstanceSettingsStore) *TargetPolicy {
	return &TargetPolicy{store: store}
}

// Check returns nil when the target may be connected to. Every rejection
// wraps ErrTargetDenied; settings that cannot be read deny the target.
func (p *TargetPolicy) Check(ctx context.Context, driver, dsn string) error {
	driver = strings.TrimSpace(driver)
	dsn = strings.TrimSpace(dsn)

	target, err := engine.New(driver)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrUnsupportedDriver, err)
	}
	classifier, ok := target.(engine.TargetClassifier)
	if !ok {
		return nil
	}

	if p.store == nil {
		return fmt.Errorf("%w: instance settings unavailable", ErrTargetDenied)
	}
	settings, found, err := p.store.GetInstanceSettings(ctx)
	if err != nil {
		return fmt.Errorf("%w: instance settings unavailable: %v", ErrTargetDenied, err)
	}
	if !found {
		return fmt.Errorf("%w: instance settings row is missing", ErrTargetDenied)
	}
	if classifier.TargetKind(dsn) == engine.TargetKindInMemory {
		if !settings.SQLiteInMemoryTargetsEnabled {
			return ErrSQLiteInMemoryTargetDisabled
		}
		return nil
	}
	if !settings.SQLiteLocalTargetsEnabled {
		return ErrSQLiteFileTargetDisabled
	}
	return nil
}

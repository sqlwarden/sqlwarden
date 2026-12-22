// Package desktop is the single-machine desktop profile.
package desktop

import (
	"context"
	"errors"
	"path/filepath"
	"slices"

	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/config"
	"github.com/sqlwarden/internal/credentials"
	"github.com/sqlwarden/internal/identity"
	"github.com/sqlwarden/internal/orgs"
	"github.com/sqlwarden/internal/profile"
)

const databaseFileName = "sqlwarden.db"

type desktopProfile struct{}

// New returns the profile of the desktop application: one local account on a
// SQLite database.
func New() profile.Profile { return desktopProfile{} }

// Name implements [profile.Profile].
func (desktopProfile) Name() string { return config.ProfileDesktop }

// Defaults implements [profile.Profile]. It moves a default database path into
// the application directory.
func (desktopProfile) Defaults(cfg *config.Config) {
	if cfg.Desktop.AppDir != "" && usesDefaultDSN(cfg.DB.DSN) {
		cfg.DB.DSN = filepath.Join(cfg.Desktop.AppDir, databaseFileName)
	}
}

// usesDefaultDSN matches the default DSN both as written and as expanded,
// because config.Load normalizes home-relative paths before a profile sees
// the config.
func usesDefaultDSN(dsn string) bool {
	def := config.Default()
	if dsn == def.DB.DSN {
		return true
	}
	if err := config.Normalize(&def); err != nil {
		return false
	}
	return dsn == def.DB.DSN
}

// Validate implements [profile.Profile]. It requires SQLite with automatic
// migration and all process kinds in one process.
func (desktopProfile) Validate(cfg config.Config) error {
	if cfg.DB.Driver != "sqlite" {
		return errors.New("profile desktop requires db.driver sqlite")
	}
	if !slices.Equal(cfg.ProcessKinds, []string{config.ProcessKindAll}) {
		return errors.New("profile desktop requires process_kinds all")
	}
	if !cfg.DB.Automigrate {
		return errors.New("profile desktop requires db.automigrate true")
	}
	return nil
}

// Setup implements [profile.Profile].
func (desktopProfile) Setup() identity.SetupStrategy { return identity.LocalSetup }

// Invitations implements [profile.Profile].
func (desktopProfile) Invitations() orgs.InvitationPolicy { return orgs.InvitationsDisabled }

// RevealPolicy implements [profile.Profile].
func (desktopProfile) RevealPolicy() credentials.RevealPolicy { return desktopRevealPolicy{} }

// SignIn implements [profile.Profile].
func (desktopProfile) SignIn(identity.AccountLookup) identity.SignInStrategy {
	return identity.SignInUnavailable
}

type desktopRevealPolicy struct{}

// Allowed implements [credentials.RevealPolicy]. The local user may always
// reveal secrets.
func (desktopRevealPolicy) Allowed(context.Context, credentials.OrgRef, access.Principal) (bool, error) {
	return true, nil
}

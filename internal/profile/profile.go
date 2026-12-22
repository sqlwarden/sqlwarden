// Package profile defines the product composition a process runs as. A
// profile selects strategies. It never contains handler logic, and handlers
// never inspect which profile is active.
package profile

import (
	"github.com/sqlwarden/internal/config"
	"github.com/sqlwarden/internal/credentials"
	"github.com/sqlwarden/internal/identity"
	"github.com/sqlwarden/internal/orgs"
)

// Profile supplies the behavior that differs between ways of running the
// product. Shared code uses these methods and never branches on Name.
type Profile interface {
	// Name returns the value of the profile setting that selects it.
	Name() string
	// Defaults fills profile-derived values that the operator left at the
	// global default.
	Defaults(*config.Config)
	// Validate rejects configuration the profile cannot run with.
	Validate(config.Config) error
	// Setup returns the strategy for first-run setup.
	Setup() identity.SetupStrategy
	// Invitations returns whether members can be invited by email.
	Invitations() orgs.InvitationPolicy
	// RevealPolicy returns the policy for reading stored connection secrets.
	RevealPolicy() credentials.RevealPolicy
	// SignIn takes the account lookup port because the password method needs
	// storage and profiles hold no database.
	SignIn(accounts identity.AccountLookup) identity.SignInStrategy
}

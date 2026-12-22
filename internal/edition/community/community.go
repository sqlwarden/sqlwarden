// Package community supplies the default AGPL edition.
package community

import "github.com/sqlwarden/internal/edition"

// Community is the edition of the open source build. It contributes no modules.
type Community struct{}

// New returns the community edition.
func New() Community { return Community{} }

// Name implements [edition.Edition].
func (Community) Name() string { return edition.CommunityName }

// Licenser implements [edition.Edition].
func (Community) Licenser() edition.Licenser { return edition.NoopLicenser{} }

// Modules implements [edition.Edition].
func (Community) Modules() []edition.Module { return nil }

var _ edition.Edition = Community{}

//go:build enterprise

// Package ee supplies the Enterprise edition implementation.
package ee

import (
	"github.com/sqlwarden/ee/assets"
	"github.com/sqlwarden/internal/audit"
	"github.com/sqlwarden/internal/edition"
)

// FeatureAuditTamperEvidence is the license feature key of the audit module.
const FeatureAuditTamperEvidence = "audit.tamper_evidence"

// auditCoreMigrationFloor is the core migration that created audit_events,
// which the enterprise audit stream chains.
const auditCoreMigrationFloor = 44

// Enterprise is the enterprise edition of the server.
type Enterprise struct{ audit AuditOptions }

// New returns the enterprise edition with default audit options: unsigned seals
// and no exporter.
func New() *Enterprise { return &Enterprise{} }

// NewWithAudit returns the enterprise edition with the given audit options.
func NewWithAudit(options AuditOptions) *Enterprise { return &Enterprise{audit: options} }

// Name implements [edition.Edition].
func (*Enterprise) Name() string { return edition.EnterpriseName }

// Licenser implements [edition.Edition].
func (*Enterprise) Licenser() edition.Licenser { return edition.NoopLicenser{} }

// Modules implements [edition.Edition]. It contributes the audit module.
func (e *Enterprise) Modules() []edition.Module {
	return []edition.Module{auditModule{options: e.audit}}
}

type auditModule struct{ options AuditOptions }

// Name implements [edition.Module].
func (auditModule) Name() string { return "audit" }

// Feature implements [edition.Module].
func (auditModule) Feature() string { return FeatureAuditTamperEvidence }

// Register implements [edition.Module]. It adds the enterprise audit migrations
// and wraps the core audit writer in an AuditWriter.
func (m auditModule) Register(registrar *edition.Registrar) error {
	if err := registrar.Migration(edition.EmbeddedMigration{
		StreamName:    "enterprise",
		Files:         assets.EmbeddedFiles,
		PostgresPath:  "migrations_postgres",
		SQLitePath:    "migrations_sqlite",
		HistoryTable:  "schema_migrations_ee",
		Compatibility: edition.CoreCompatibility{Minimum: auditCoreMigrationFloor},
	}); err != nil {
		return err
	}
	deps := registrar.Deps()
	return registrar.DecorateAudit(func(core audit.Writer) audit.Writer {
		return NewAuditWriter(core, deps, m.options)
	})
}

var _ edition.Edition = (*Enterprise)(nil)

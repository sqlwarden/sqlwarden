package query

import (
	"slices"

	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/engine"
	"github.com/sqlwarden/internal/engine/classifier"
	"github.com/sqlwarden/internal/engine/transaction"
)

// AgentCapabilities describes candidate modes, not authorization or rollback guarantees.
type AgentCapabilities struct {
	AnalyzeQuery           bool `json:"analyze_query"`
	SingleRead             bool `json:"single_read"`
	PlainExplain           bool `json:"plain_explain"`
	AutoCommitDML          bool `json:"auto_commit_dml"`
	AutoCommitDDL          bool `json:"auto_commit_ddl"`
	MayRequireConfirmation bool `json:"may_require_confirmation"`
	AtomicBatchEligible    bool `json:"atomic_batch_eligible"`
	ReadOnlySession        bool `json:"read_only_session"`
	WriteTransaction       bool `json:"write_transaction"`
	TransactionalDDL       bool `json:"transactional_ddl"`
}

// DelegatedCapabilities intersects the catalog's effective operations with
// registered agent support. It neither resolves the connection nor runs SQL.
func DelegatedCapabilities(driver string, operations []string) AgentCapabilities {
	c, ok := RegisteredClassifier(driver)
	if !ok {
		return AgentCapabilities{}
	}
	// Both stateless reads and changes require the engine's read-only opt-in.
	if _, ok := c.(engine.ReadOnlyDriver); !ok {
		return AgentCapabilities{}
	}
	agent, ok := c.(classifier.AgentClassifier)
	if !ok {
		return AgentCapabilities{}
	}
	forms := agent.AgentStatements()
	_, actual := c.(engine.ActualPlanner)
	_, planner := c.(engine.ReadOnlyPlanner)
	read := forms.Read && slices.Contains(operations, access.PermConnDQL)
	dml := forms.DML && slices.Contains(operations, access.PermConnDML)
	ddl := forms.DDL && slices.Contains(operations, access.PermConnDDL)
	_, batch := c.(transaction.AtomicBatch)
	_, reads := c.(transaction.ReadOnlySession)
	_, writes := c.(transaction.Interactive)
	_, manual := c.(transaction.ManualCommitSession)
	_, schema := c.(transaction.TransactionalDDL)
	return AgentCapabilities{
		AnalyzeQuery:           actual && read && dml,
		SingleRead:             read,
		PlainExplain:           read && (forms.PlainExplain || planner),
		AutoCommitDML:          dml,
		AutoCommitDDL:          ddl,
		MayRequireConfirmation: dml,
		AtomicBatchEligible:    batch && (dml || (ddl && schema)),
		ReadOnlySession:        reads && read,
		WriteTransaction:       (writes || manual) && (dml || (ddl && schema)),
		TransactionalDDL:       ddl && schema,
	}
}

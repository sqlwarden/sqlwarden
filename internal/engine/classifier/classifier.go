// Package classifier defines the SQL classification capability: determining the
// coarse class (DQL/DML/DDL) of a statement so the runtime can authorize it
// against the right connection permission. An engine provides classification by
// implementing Classifier; it is stateless and never touches a live connection.
package classifier

import "context"

// Kind is the coarse statement class used for RBAC query-execution checks.
type Kind string

const (
	// KindUnknown means the statement could not be safely classified; callers
	// must treat it as the most restrictive class.
	KindUnknown Kind = "unknown"
	// KindDQL is a read-only query (SELECT and friends).
	KindDQL Kind = "dql"
	// KindDML mutates data (INSERT/UPDATE/DELETE/…).
	KindDML Kind = "dml"
	// KindDDL changes schema (CREATE/ALTER/DROP/…).
	KindDDL Kind = "ddl"
)

// Classifier determines the coarse class of SQL statements. It is stateless and
// does not require a live connection, so it can authorize a query before the
// engine connects.
type Classifier interface {
	// Classify returns the class of the SQL in req. Callers must refuse the SQL
	// when it returns an error.
	Classify(ctx context.Context, req Request) (Result, error)
}

// AgentStatements describes the single-statement forms a classifier recognizes
// for agent calls. Individual statements still require classification.
type AgentStatements struct {
	Read, PlainExplain, DML, DDL bool
}

// AgentClassifier reports agent forms without parsing sample SQL or connecting.
type AgentClassifier interface {
	Classifier
	// AgentStatements returns supported forms, not a decision for any given SQL.
	AgentStatements() AgentStatements
}

// Request is the SQL to classify.
type Request struct {
	SQL string
	// PlainExplainOnly classifies plans with execution or formatting options as unknown.
	PlainExplainOnly bool
	// AgentChange excludes plans and scripts from delegated changes.
	AgentChange bool
}

// Result is the classification outcome. A multi-statement script reports a
// mutation class when all mutations have that class. Unknown statements or a
// mixture of DML and DDL are KindUnknown so callers require broad execute
// permission.
type Result struct {
	Kind   Kind   `json:"kind"`
	Source string `json:"source,omitempty"` // which classifier produced the result
	// StatementCount is the number of statements found in the input, when the
	// classifier is able to determine it. It is 0 when unknown, so callers must
	// not treat 0 as "single statement".
	StatementCount int `json:"statement_count,omitempty"`
	// ReturnsRows reports that the SQL consists of queries whose rows the caller
	// should show even when Kind is not KindDQL, such as a locking read. It says
	// nothing about safety. A classifier that does not determine it leaves it
	// false.
	ReturnsRows bool `json:"returns_rows,omitempty"`
}

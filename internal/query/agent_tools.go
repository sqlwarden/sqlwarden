package query

import (
	"slices"

	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/engine/transaction"
)

// Support says whether a delegated principal can use one tool on a connection.
type Support string

const (
	// ToolUnavailable means the engine or the effective permissions rule the tool
	// out. A call is refused before the target opens.
	ToolUnavailable Support = "unavailable"
	// ToolConditional means the tool needs a prerequisite that SQLWarden checks
	// on the target during the call.
	ToolConditional Support = "conditional"
	// ToolSupported means the engine and the effective permissions allow the tool.
	// Each statement is still checked.
	ToolSupported Support = "supported"
)

// SessionSupport lists each database session mode on its own.
type SessionSupport struct {
	ReadOnly    Support `json:"read_only"`
	WriteAuto   Support `json:"write_auto"`
	WriteManual Support `json:"write_manual"`
	Native      Support `json:"native"`
}

// ToolSupport lists the tools for one connection by name. Like
// [AgentCapabilities] it guides a choice and authorizes nothing.
type ToolSupport struct {
	RunQuery      Support        `json:"run_query"`
	ExplainQuery  Support        `json:"explain_query"`
	AnalyzeQuery  Support        `json:"analyze_query"`
	ApplyChange   Support        `json:"apply_change"`
	ApplyBatch    Support        `json:"apply_batch"`
	OpenSession   SessionSupport `json:"open_session"`
	ExecuteNative Support        `json:"execute_native"`
}

// DelegatedTools reports the tools that a registered engine and the catalog's
// effective operations allow. It neither resolves the connection nor runs SQL.
func DelegatedTools(driver string, operations []string) ToolSupport {
	caps := DelegatedCapabilities(driver, operations)
	c, _ := RegisteredClassifier(driver)
	_, autoCommit := c.(transaction.AutoCommitSession)
	readOnly := supported(caps.ReadOnlySession)
	if _, needsPreflight := c.(transaction.ReadOnlySessionPreflight); needsPreflight && caps.ReadOnlySession {
		readOnly = ToolConditional
	}
	// apply_batch and the writable session modes always need both permissions.
	both := slices.Contains(operations, access.PermConnDQL) && slices.Contains(operations, access.PermConnDML)
	manual := supported(caps.WriteTransaction && both)
	if _, needsPreflight := c.(transaction.ManualCommitSession); needsPreflight && caps.WriteTransaction && both {
		manual = ToolConditional
	}
	return ToolSupport{
		RunQuery:      supported(caps.SingleRead),
		ExplainQuery:  supported(caps.PlainExplain),
		AnalyzeQuery:  conditional(caps.AnalyzeQuery),
		ApplyChange:   supported(caps.AutoCommitDML || caps.AutoCommitDDL),
		ApplyBatch:    supported(caps.AtomicBatchEligible && both),
		ExecuteNative: ToolUnavailable,
		OpenSession: SessionSupport{
			ReadOnly:    readOnly,
			WriteAuto:   supported(autoCommit && both),
			WriteManual: manual,
			Native:      ToolUnavailable,
		},
	}
}

// WithNative applies native execution discovery to the connection's planning hints.
// It uses metadata and the registered capability only, without opening a target.
func (t ToolSupport) WithNative(driver string, operations []string, optedIn bool) ToolSupport {
	allowed := optedIn && slices.Contains(operations, access.PermConnExecute)
	t.ExecuteNative = conditional(allowed && nativeDriver(driver, false) != nil)
	t.OpenSession.Native = conditional(allowed && nativeDriver(driver, true) != nil)
	return t
}

// CanOpenLegacyWritableSession reports whether the earlier read_write form can
// be listed for this engine and effective permissions. It authorizes nothing.
func CanOpenLegacyWritableSession(driver string, operations []string) bool {
	c, _ := RegisteredClassifier(driver)
	_, interactive := c.(transaction.Interactive)
	return interactive && (slices.Contains(operations, access.PermConnDML) || slices.Contains(operations, access.PermConnDDL))
}

func supported(ok bool) Support {
	if ok {
		return ToolSupported
	}
	return ToolUnavailable
}

func conditional(ok bool) Support {
	if ok {
		return ToolConditional
	}
	return ToolUnavailable
}

// checked adds the permissions a named writable mode needs to keep working. An
// owner without them can still list, roll back and close the session.
func (a *interactive) checked(operation string, required []string) []string {
	if !a.named || a.status.Access == "read_only" || !slices.Contains([]string{"open_session", "execute_in_session", "commit"}, operation) {
		return required
	}
	checked := slices.Clone(required)
	for _, perm := range []string{access.PermConnDQL, access.PermConnDML} {
		if !slices.Contains(checked, perm) {
			checked = append(checked, perm)
		}
	}
	return checked
}

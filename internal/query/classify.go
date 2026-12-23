package query

import (
	"github.com/sqlwarden/internal/engine"
	"github.com/sqlwarden/internal/engine/classifier"
	"github.com/sqlwarden/internal/engine/errcode"
	"github.com/sqlwarden/internal/engine/explain"
	"github.com/sqlwarden/internal/engine/safety"
)

// sourceNone marks a result for an engine that has no analyzer of its own.
const sourceNone = "none"

// Analyzers resolves the stateless per-engine SQL capabilities the query use
// cases depend on. Each driver argument is the engine's registered name.
type Analyzers interface {
	// Classifier returns the engine's classifier. It is never nil: SQL of an
	// engine without one must be classified as unknown, not as a read.
	Classifier(driver string) classifier.Classifier
	// SafetyChecker returns the engine's checker for statements that affect
	// every row.
	SafetyChecker(driver string) safety.Checker
	// Explainer returns false when the engine cannot explain statements.
	Explainer(driver string) (explain.Explainer, bool)
	// ErrorCodes returns false when the engine does not expose error codes.
	ErrorCodes(driver string) (errcode.Extractor, bool)
}

// EngineAnalyzers resolves capabilities from the registered engines by
// type-asserting a fresh, unconnected driver instance.
type EngineAnalyzers struct{}

var _ Analyzers = EngineAnalyzers{}

// RegisteredClassifier resolves only a classifier implemented by the
// registered engine. Callers that must prove SQL properties, such as exports,
// must not fall back to a heuristic.
func RegisteredClassifier(driver string) (classifier.Classifier, bool) {
	d, err := engine.New(driver)
	if err != nil {
		return nil, false
	}
	c, ok := d.(classifier.Classifier)
	return c, ok
}

// Classifier implements [Analyzers]. Every shipped engine has its own
// classifier; without one, each statement is unknown and needs the broad execute
// permission. Only an engine_onboarding development build guesses instead.
func (EngineAnalyzers) Classifier(driver string) classifier.Classifier {
	if c, ok := RegisteredClassifier(driver); ok {
		return c
	}
	return fallbackClassifier()
}

// SafetyChecker implements [Analyzers]. Every shipped engine has its own
// checker; without one, each statement needs confirmation. Only an
// engine_onboarding development build guesses instead.
func (EngineAnalyzers) SafetyChecker(driver string) safety.Checker {
	d, err := engine.New(driver)
	if err == nil {
		if c, ok := d.(safety.Checker); ok {
			return c
		}
	}
	return fallbackSafetyChecker()
}

// Explainer has no heuristic fallback: an engine either has a real EXPLAIN
// form or it does not.
func (EngineAnalyzers) Explainer(driver string) (explain.Explainer, bool) {
	d, err := engine.New(driver)
	if err != nil {
		return nil, false
	}
	e, ok := d.(explain.Explainer)
	return e, ok
}

// ErrorCodes has no fallback: an engine either can extract a safe error code
// from its driver errors or it cannot.
func (EngineAnalyzers) ErrorCodes(driver string) (errcode.Extractor, bool) {
	d, err := engine.New(driver)
	if err != nil {
		return nil, false
	}
	e, ok := d.(errcode.Extractor)
	return e, ok
}

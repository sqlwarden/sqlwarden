//go:build !engine_onboarding || enterprise

package query

import (
	"context"

	"github.com/sqlwarden/internal/engine/classifier"
	"github.com/sqlwarden/internal/engine/safety"
)

// fallbackClassifier serves an engine without a classifier of its own. It never
// guesses: every statement needs the broad execute permission.
func fallbackClassifier() classifier.Classifier { return unclassified{} }

// fallbackSafetyChecker serves an engine without a safety checker of its own.
// It never guesses: every statement needs explicit confirmation.
func fallbackSafetyChecker() safety.Checker { return unchecked{} }

type unclassified struct{}

// Classify implements [classifier.Classifier].
func (unclassified) Classify(context.Context, classifier.Request) (classifier.Result, error) {
	return classifier.Result{Kind: classifier.KindUnknown, Source: sourceNone}, nil
}

type unchecked struct{}

// Check implements [safety.Checker].
func (unchecked) Check(_ context.Context, req safety.Request) (safety.Result, error) {
	return safety.Result{
		Unsafe:     true,
		Statements: []safety.UnsafeStatement{{Kind: safety.KindUnsafeMissingWhere, EndOffset: len(req.SQL)}},
		Source:     sourceNone,
	}, nil
}

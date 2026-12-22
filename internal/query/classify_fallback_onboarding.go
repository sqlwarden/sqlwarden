//go:build engine_onboarding && !enterprise

package query

import (
	"github.com/sqlwarden/internal/engine/classifier"
	"github.com/sqlwarden/internal/engine/safety"
)

// fallbackClassifier guesses by keyword, so a new engine can be tried before it
// has a classifier.
func fallbackClassifier() classifier.Classifier { return classifier.NewHeuristic() }

// fallbackSafetyChecker guesses by keyword, so a new engine can be tried before
// it has a safety checker.
func fallbackSafetyChecker() safety.Checker { return safety.NewHeuristic() }

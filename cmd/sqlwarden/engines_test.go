package main

import (
	"testing"

	"github.com/sqlwarden/internal/engine"
	"github.com/sqlwarden/internal/engine/safety"
	"github.com/sqlwarden/internal/query"
)

// TestEveryEngineClassifiesItsOwnSQL covers the engines linked into this binary,
// so the enterprise-tagged run also covers engines an edition adds.
func TestEveryEngineClassifiesItsOwnSQL(t *testing.T) {
	engines := engine.Engines()
	if len(engines) == 0 {
		t.Fatal("no engine is registered")
	}
	for _, set := range engines {
		if _, ok := query.RegisteredClassifier(string(set.Engine.ID)); !ok {
			t.Errorf("engine %s has no classifier.Classifier: see section 4 of docs/adding-a-database-engine.md", set.Engine.ID)
		}
		driver, err := engine.New(string(set.Engine.ID))
		if err != nil {
			t.Errorf("engine %s: %v", set.Engine.ID, err)
			continue
		}
		if _, ok := driver.(safety.Checker); !ok {
			t.Errorf("engine %s has no safety.Checker: see section 4 of docs/adding-a-database-engine.md", set.Engine.ID)
		}
	}
}

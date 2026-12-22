package query

import (
	"context"
	"testing"

	"github.com/sqlwarden/internal/engine/classifier"
	_ "github.com/sqlwarden/internal/engine/engines/sqlite"
)

func TestRegisteredClassifierUsesSQLiteEngine(t *testing.T) {
	c, ok := RegisteredClassifier("sqlite")
	if !ok {
		t.Fatal("sqlite must advertise a registered classifier")
	}

	tests := []struct {
		sql  string
		want classifier.Kind
	}{
		{sql: "SELECT 1", want: classifier.KindDQL},
		{sql: "DELETE FROM t", want: classifier.KindDML},
		{sql: "PRAGMA foreign_keys", want: classifier.KindUnknown},
	}
	for _, test := range tests {
		got, err := c.Classify(context.Background(), classifier.Request{SQL: test.sql})
		if err != nil {
			t.Fatalf("Classify(%q): %v", test.sql, err)
		}
		if got.Kind != test.want {
			t.Errorf("Classify(%q) kind = %q, want %q", test.sql, got.Kind, test.want)
		}
	}
}

func TestEngineExplainerUnknownDriverReturnsNotOK(t *testing.T) {
	if _, ok := (EngineAnalyzers{}).Explainer("not-a-real-driver"); ok {
		t.Fatal("expected an unregistered driver to report no Explainer")
	}
}

package oracle

import (
	"context"
	"strings"
	"testing"

	"github.com/sqlwarden/internal/engine/completion"
	"github.com/sqlwarden/internal/engine/metadata"
	"github.com/sqlwarden/internal/engine/metadata/metadatatest"
)

func TestOracleCompleteKeywords(t *testing.T) {
	d := &oracleDriver{}
	res, err := d.Complete(context.Background(), completion.Request{SQL: "SEL", CursorOffset: 3})
	if err != nil {
		t.Fatalf("Complete: %v", err)
	}
	found := false
	for _, s := range res.Suggestions {
		if s.Label == "SELECT" && s.Kind == "keyword" {
			found = true
		}
		if s.ReplaceStart != 0 || s.ReplaceEnd != 3 {
			t.Errorf("replace span = [%d,%d], want [0,3]", s.ReplaceStart, s.ReplaceEnd)
		}
	}
	if !found {
		t.Fatalf("SELECT keyword missing from %v", res.Suggestions)
	}
}

func TestOracleCompleteCursorOutOfRange(t *testing.T) {
	d := &oracleDriver{}
	if _, err := d.Complete(context.Background(), completion.Request{SQL: "SELECT", CursorOffset: 99}); err == nil {
		t.Fatal("expected out-of-range error")
	}
}

func TestOracleCompletionVocabulary(t *testing.T) {
	v := (&oracleDriver{}).CompletionVocabulary()
	if v.Dialect != "oracle" {
		t.Fatalf("dialect = %q", v.Dialect)
	}
	if v.Version == "" {
		t.Fatal("vocabulary needs a deterministic version")
	}
	joined := ""
	for _, s := range v.Suggestions {
		joined += " " + s.Label
	}
	if !strings.Contains(strings.ToUpper(joined), "SELECT") {
		t.Fatalf("vocabulary missing SELECT: %q", joined)
	}
}

func TestOracleCompletionVocabularyFunctionsUseSharedKindScore(t *testing.T) {
	functions := 0
	for _, s := range (&oracleDriver{}).CompletionVocabulary().Suggestions {
		if s.Kind != "function" {
			continue
		}
		functions++
		if s.Score != completion.KindScore("function") {
			t.Fatalf("%s score = %d, want %d", s.Label, s.Score, completion.KindScore("function"))
		}
	}
	if functions == 0 {
		t.Fatal("vocabulary has no functions")
	}
}

func oracleCompletionView(defaultSchema string, objects []metadata.Object, refs []metadata.ObjectRef) *metadata.CompletionView {
	scope := metadata.NewScopePath(metadata.ScopeSegment{Kind: "schema", Name: defaultSchema})
	return metadatatest.Build((&oracleDriver{}).Tree(), metadatatest.Fixture{DefaultScope: scope, Objects: objects, Refs: refs})
}

func TestOracleCompleteColumnsFromSchema(t *testing.T) {
	d := &oracleDriver{}
	hr := oracleSchemaScope("HR")
	view := oracleCompletionView("HR", []metadata.Object{{
		Ref:        metadata.ObjectRef{Scope: hr, Kind: "table", Name: "EMPLOYEES"},
		Relational: &metadata.RelationalDetail{Columns: []metadata.Column{{Name: "EMPLOYEE_ID"}, {Name: "FIRST_NAME"}}},
	}}, nil)
	const sql = "SELECT  FROM EMPLOYEES"
	res, err := d.Complete(context.Background(), completion.Request{
		SQL: sql, CursorOffset: len("SELECT "), Metadata: view, ConnectionID: "conn-1",
	})
	if err != nil {
		t.Fatalf("Complete: %v", err)
	}
	var cols []string
	for _, s := range res.Suggestions {
		if s.Kind == "column" {
			cols = append(cols, s.Label)
		}
	}
	if len(cols) < 2 {
		t.Fatalf("expected EMPLOYEES columns, got suggestions %+v", res.Suggestions)
	}
}

func TestOracleCompletionCatalogAndIdentifierInsertion(t *testing.T) {
	scope := oracleSchemaScope("HR")
	table := metadata.ObjectRef{Scope: scope, Kind: "table", Name: "EMP"}
	view := oracleCompletionView("HR",
		[]metadata.Object{{Ref: table, Relational: &metadata.RelationalDetail{Columns: []metadata.Column{{Name: "Job No"}, {Name: "account.Total"}}}}},
		[]metadata.ObjectRef{
			{Scope: scope, Kind: "table", Name: "UNINSPECTED"},
			{Scope: scope, Kind: "function", Name: "CALCULATE_TAX"},
			{Scope: scope, Kind: "sequence", Name: "ORDER_SEQ"},
		})
	for _, tt := range []struct{ sql, label, insert string }{
		{"SELECT * FROM UNI|", "UNINSPECTED", "UNINSPECTED"},
		{"SELECT HR.CALC| FROM EMP", "CALCULATE_TAX", "CALCULATE_TAX"},
		{"SELECT ORDER_SEQ.| FROM EMP", "NEXTVAL", "NEXTVAL"},
		{"SELECT e.\"Job |No\" FROM EMP e", "Job No", `"Job No"`},
		{"SELECT e.\"account.|Total\" FROM EMP e", "account.Total", `"account.Total"`},
		{"WITH recent AS (SELECT 1 AS local_id FROM dual) SELECT r.| FROM recent r", "LOCAL_ID", "LOCAL_ID"},
		{"WITH \"Recent Jobs\" AS (SELECT 1 AS \"Job No\" FROM dual) SELECT r.| FROM \"Recent Jobs\" r", "Job No", `"Job No"`},
	} {
		cursor := strings.IndexByte(tt.sql, '|')
		query := strings.Replace(tt.sql, "|", "", 1)
		result, err := (&oracleDriver{}).Complete(context.Background(), completion.Request{SQL: query, CursorOffset: cursor, Metadata: view})
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for _, candidate := range result.Suggestions {
			if candidate.Label != tt.label {
				continue
			}
			found = true
			if candidate.InsertText != tt.insert {
				t.Errorf("%s: insert %q, want %q", tt.sql, candidate.InsertText, tt.insert)
			}
			if strings.Contains(tt.sql, "e.\"") {
				applied := query[:candidate.ReplaceStart] + candidate.InsertText + query[candidate.ReplaceEnd:]
				if applied != "SELECT e."+tt.insert+" FROM EMP e" {
					t.Errorf("quoted replacement: %s", applied)
				}
			}
		}
		if !found {
			t.Errorf("%s: missing %s: %+v", tt.sql, tt.label, result.Suggestions)
		}
	}
}

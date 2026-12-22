package postgres

import (
	"context"
	"strings"
	"testing"

	"github.com/sqlwarden/internal/engine/completion"
	"github.com/sqlwarden/internal/engine/completion/core"
	"github.com/sqlwarden/internal/engine/metadata"
	"github.com/sqlwarden/internal/engine/metadata/metadatatest"
)

func TestPostgresCompleteKeywordsAndSchema(t *testing.T) {
	driver := &Driver{}
	keywordResult, err := driver.Complete(context.Background(), completion.Request{
		SQL: "SEL", CursorOffset: 3,
	})
	if err != nil {
		t.Fatal(err)
	}
	requireCompletion(t, keywordResult, "SELECT", "keyword")

	view := completionTestView("public")
	sql := "SELECT  FROM public.users"
	result, err := driver.Complete(context.Background(), completion.Request{
		SQL: sql, CursorOffset: len("SELECT "),
		Metadata:     view,
		ConnectionID: "7",
	})
	if err != nil {
		t.Fatal(err)
	}
	requireCompletion(t, result, "display name", "column")

	fromSQL := "SELECT * FROM "
	result, err = driver.Complete(context.Background(), completion.Request{
		SQL: fromSQL, CursorOffset: len(fromSQL),
		Metadata: view,
	})
	if err != nil {
		t.Fatal(err)
	}
	suggestion := requireCompletion(t, result, "Order Items", "table")
	if suggestion.InsertText != `"Order Items"` {
		t.Fatalf("quoted insert text = %q", suggestion.InsertText)
	}
}

func TestPostgresCompleteClassifiesCursorContext(t *testing.T) {
	driver := &Driver{}
	view := completionTestView("public")

	fromSQL := "SELECT * FROM "
	result, err := driver.Complete(context.Background(), completion.Request{
		SQL: fromSQL, CursorOffset: len(fromSQL), Metadata: view,
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.Context != core.PositionRelation {
		t.Fatalf("Context = %q, want %q", result.Context, core.PositionRelation)
	}

	keywordSQL := `SELECT * FROM users `
	result, err = driver.Complete(context.Background(), completion.Request{
		SQL: keywordSQL, CursorOffset: len(keywordSQL), Metadata: view,
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.Context != core.PositionKeyword {
		t.Fatalf("Context = %q, want %q", result.Context, core.PositionKeyword)
	}
}

func TestPostgresCompleteRejectsInvalidCursorAndCancellation(t *testing.T) {
	driver := &Driver{}
	if _, err := driver.Complete(context.Background(), completion.Request{SQL: "x", CursorOffset: 2}); err == nil {
		t.Fatal("expected invalid cursor error")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := driver.Complete(ctx, completion.Request{}); err == nil {
		t.Fatal("expected cancellation")
	}
}

func TestPostgresCompletionQuotesReservedIdentifier(t *testing.T) {
	if got := postgresQuoteCompletionIdentifier("order"); got != `"order"` {
		t.Fatalf("reserved identifier insertion = %q", got)
	}
}

func TestPostgresCompletionDefaultSchema(t *testing.T) {
	tree := (&Driver{}).Tree()
	app := metadata.NewScopePath(metadata.ScopeSegment{Kind: "database", Name: "app"})
	schema := func(name string) metadata.ScopePath {
		return app.Child(metadata.ScopeSegment{Kind: "schema", Name: name})
	}
	cases := []struct {
		name string
		view *metadata.CompletionView
		want string
	}{
		{"default scope", metadatatest.Build(tree, metadatatest.Fixture{DefaultScope: schema("tenant"), Scopes: []metadata.ScopePath{schema("public"), schema("tenant")}}), "tenant"},
		{"public listed", metadatatest.Build(tree, metadatatest.Fixture{Scopes: []metadata.ScopePath{schema("public"), schema("tenant")}}), "public"},
		{"only schema", metadatatest.Build(tree, metadatatest.Fixture{Scopes: []metadata.ScopePath{schema("only_schema")}}), "only_schema"},
	}
	for _, tc := range cases {
		if got := postgresCompletionDefaultSchema(tc.view); got != tc.want {
			t.Errorf("%s: got %q want %q", tc.name, got, tc.want)
		}
	}
}

func TestPostgresCompleteUsesDefaultSchemaForUnqualifiedTables(t *testing.T) {
	driver := &Driver{}
	root := metadata.NewScopePath(metadata.ScopeSegment{Kind: "database", Name: "analytics"})
	public := root.Child(metadata.ScopeSegment{Kind: "schema", Name: "public"})
	tenant := root.Child(metadata.ScopeSegment{Kind: "schema", Name: "tenant"})
	objects := []metadata.Object{
		{
			Ref: metadata.ObjectRef{Scope: public, Kind: "table", Name: "public_orders"},
			Relational: &metadata.RelationalDetail{Columns: []metadata.Column{{
				Name: "id", DataType: "bigint",
			}}},
		},
		{
			Ref: metadata.ObjectRef{Scope: tenant, Kind: "table", Name: "tenant_orders"},
			Relational: &metadata.RelationalDetail{Columns: []metadata.Column{{
				Name: "id", DataType: "bigint",
			}}},
		},
	}
	view := metadatatest.Build(driver.Tree(), metadatatest.Fixture{DefaultScope: tenant, Objects: objects})
	sql := "SELECT * FROM "
	result, err := driver.Complete(context.Background(), completion.Request{
		SQL: sql, CursorOffset: len(sql), Metadata: view,
	})
	if err != nil {
		t.Fatal(err)
	}
	requireCompletion(t, result, "tenant_orders", "table")
	requireNoCompletion(t, result, "public_orders", "table")
}

func TestPostgresCompleteHidesNativeParserArtifacts(t *testing.T) {
	driver := &Driver{}
	view := completionTestView("public")

	afterSelectList := "SELECT * "
	result, err := driver.Complete(context.Background(), completion.Request{
		SQL: afterSelectList, CursorOffset: len(afterSelectList),
		Metadata: view,
	})
	if err != nil {
		t.Fatal(err)
	}
	requireCompletion(t, result, "FROM", "keyword")
	requireNoCompletion(t, result, ",", "keyword")
	requireNoCompletion(t, result, ";", "keyword")

	afterFrom := "SELECT * FROM "
	result, err = driver.Complete(context.Background(), completion.Request{
		SQL: afterFrom, CursorOffset: len(afterFrom),
		Metadata: view,
	})
	if err != nil {
		t.Fatal(err)
	}
	requireCompletion(t, result, "users", "table")
	requireNoCompletion(t, result, "_x", "table")
	requireNoCompletion(t, result, "(", "keyword")
}

func TestPostgresCompleteCuratesCompletedRelationContext(t *testing.T) {
	driver := &Driver{}
	view := completionTestView("public")

	sql := "SELECT * FROM users "
	result, err := driver.Complete(context.Background(), completion.Request{
		SQL: sql, CursorOffset: len(sql),
		Metadata:    view,
		TriggerKind: completion.TriggerInvoked,
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, label := range []string{"AS", "JOIN", "WHERE", "GROUP", "ORDER", "LIMIT"} {
		requireCompletion(t, result, label, "keyword")
	}
	for _, label := range []string{"ABORT", "ALTER", "DATABASE", "ON", "USING"} {
		requireNoCompletion(t, result, label, "keyword")
	}

	joinedSQL := "SELECT * FROM users u JOIN \"Order Items\" oi "
	result, err = driver.Complete(context.Background(), completion.Request{
		SQL: joinedSQL, CursorOffset: len(joinedSQL),
		Metadata:    view,
		TriggerKind: completion.TriggerInvoked,
	})
	if err != nil {
		t.Fatal(err)
	}
	requireCompletion(t, result, "ON", "keyword")
	requireCompletion(t, result, "USING", "keyword")
	requireNoCompletion(t, result, "AS", "keyword")
	requireNoCompletion(t, result, "ALTER", "keyword")
}

func TestPostgresCompleteUsesStatementAtCursor(t *testing.T) {
	driver := &Driver{}
	view := completionTestView("public")
	sql := `select s.first_name, s.last_name, a.address from staff s
join store st
on s.staff_id = st.manager_staff_id
join address a
on a.address_id = s.address_id;

select * from `
	result, err := driver.Complete(context.Background(), completion.Request{
		SQL: sql, CursorOffset: len(sql),
		Metadata: view,
	})
	if err != nil {
		t.Fatal(err)
	}
	requireCompletion(t, result, "users", "table")
}

func TestPostgresCompleteRecoversNewSelectWithoutSemicolon(t *testing.T) {
	driver := &Driver{}
	view := completionTestView("public")
	sql := `select s.first_name, s.last_name, a.address from staff s
join store st
on s.staff_id = st.manager_staff_id
join address a
on a.address_id = s.address_id;

select * from actor

select * from `
	result, err := driver.Complete(context.Background(), completion.Request{
		SQL: sql, CursorOffset: len(sql),
		Metadata: view,
	})
	if err != nil {
		t.Fatal(err)
	}
	requireCompletion(t, result, "users", "table")
}

func TestPostgresCompletionRecoveryDoesNotSplitNestedSelects(t *testing.T) {
	for _, sql := range []string{
		"WITH recent AS (\n  SELECT * FROM users\n)\nSELECT * FROM ",
		"SELECT * FROM (\n  SELECT * FROM users\n) nested WHERE ",
	} {
		if recovered, _, ok := postgresCompletionRecoveryStatement(sql, len(sql)); ok {
			t.Fatalf("unexpected recovery statement %q for %q", recovered, sql)
		}
	}
}

func TestPostgresCompleteRespectsQualifiedAliasesAndJoinConflicts(t *testing.T) {
	driver := &Driver{}
	objects := []metadata.Object{
		{
			Ref: metadata.ObjectRef{Scope: completionTestScope("public"), Kind: "table", Name: "inventory"},
			Relational: &metadata.RelationalDetail{Columns: []metadata.Column{
				{Name: "id", DataType: "bigint"}, {Name: "inventory_name", DataType: "text"},
			}},
		},
		{
			Ref: metadata.ObjectRef{Scope: completionTestScope("public"), Kind: "table", Name: "store"},
			Relational: &metadata.RelationalDetail{Columns: []metadata.Column{
				{Name: "id", DataType: "bigint"}, {Name: "store_name", DataType: "text"},
			}},
		},
	}
	view := metadatatest.Build((&Driver{}).Tree(), metadatatest.Fixture{DefaultScope: completionTestScope("public"), Objects: objects})

	qualifiedSQL := "SELECT * FROM inventory i JOIN store s ON i.id = s.id WHERE s."
	qualified, err := driver.Complete(context.Background(), completion.Request{
		SQL: qualifiedSQL, CursorOffset: len(qualifiedSQL),
		Metadata: view,
	})
	if err != nil {
		t.Fatal(err)
	}
	requireCompletion(t, qualified, "store_name", "column")
	requireNoCompletion(t, qualified, "inventory_name", "column")

	unqualifiedSQL := "SELECT * FROM inventory i JOIN store s ON i.id = s.id WHERE "
	unqualified, err := driver.Complete(context.Background(), completion.Request{
		SQL: unqualifiedSQL, CursorOffset: len(unqualifiedSQL),
		Metadata: view,
	})
	if err != nil {
		t.Fatal(err)
	}
	requireCompletion(t, unqualified, "i.id", "column")
	requireCompletion(t, unqualified, "s.id", "column")
	requireCompletion(t, unqualified, "inventory_name", "column")
	requireCompletion(t, unqualified, "store_name", "column")
}

func TestPostgresCompleteUsesFinalAliasAfterEarlierQualifiedColumn(t *testing.T) {
	driver := &Driver{}
	objects := []metadata.Object{
		{
			Ref: metadata.ObjectRef{Scope: completionTestScope("public"), Kind: "table", Name: "film"},
			Relational: &metadata.RelationalDetail{Columns: []metadata.Column{
				{Name: "film_id", DataType: "smallint"},
				{Name: "description", DataType: "text"},
			}},
		},
		{
			Ref: metadata.ObjectRef{Scope: completionTestScope("public"), Kind: "table", Name: "film_actor"},
			Relational: &metadata.RelationalDetail{Columns: []metadata.Column{
				{Name: "actor_id", DataType: "smallint"},
				{Name: "film_id", DataType: "smallint"},
			}},
		},
	}
	view := metadatatest.Build((&Driver{}).Tree(), metadatatest.Fixture{DefaultScope: completionTestScope("public"), Objects: objects})

	sql := "select * from film f\njoin film_actor fa\nwhere f.\"description\" = fa."
	result, err := driver.Complete(context.Background(), completion.Request{
		SQL: sql, CursorOffset: len(sql),
		Metadata:    view,
		TriggerKind: completion.TriggerAutomatic,
		TriggerChar: ".",
	})
	if err != nil {
		t.Fatal(err)
	}
	requireCompletion(t, result, "actor_id", "column")
	requireCompletion(t, result, "film_id", "column")
	requireNoCompletion(t, result, "description", "column")
}

func TestPostgresAutomaticBareSelectIsCurated(t *testing.T) {
	driver := &Driver{}
	sql := "SELECT "
	result, err := driver.Complete(context.Background(), completion.Request{
		SQL: sql, CursorOffset: len(sql), TriggerKind: completion.TriggerAutomatic,
	})
	if err != nil {
		t.Fatal(err)
	}
	requireCompletion(t, result, "COUNT", "function")
	requireCompletion(t, result, "DISTINCT", "keyword")
	if len(result.Suggestions) != 10 {
		t.Fatalf("curated suggestions = %d, want 10: %+v", len(result.Suggestions), result.Suggestions)
	}
	requireNoCompletion(t, result, "ALTER", "keyword")
}

func TestPostgresCompletionVocabulary(t *testing.T) {
	vocabulary := (&Driver{}).CompletionVocabulary()
	if vocabulary.Dialect != "postgres" || vocabulary.Version == "" {
		t.Fatalf("invalid vocabulary metadata: %+v", vocabulary)
	}
	requireCompletion(t, completion.Result{Suggestions: vocabulary.Suggestions}, "SELECT", "keyword")
	requireCompletion(t, completion.Result{Suggestions: vocabulary.Suggestions}, "count", "function")
	requireCompletion(t, completion.Result{Suggestions: vocabulary.Suggestions}, "sum", "function")
}

func TestPostgresSuggestionRankingPrioritizesTypedPrefix(t *testing.T) {
	suggestions := []completion.Suggestion{
		{Label: "consumer", Score: 100},
		{Label: "summary", Score: 1},
		{Label: "gross_sum", Score: 100},
		{Label: "SUM", Score: 1},
	}
	sortSuggestions(suggestions, "sum")
	want := []string{"SUM", "summary", "gross_sum", "consumer"}
	for i, label := range want {
		if suggestions[i].Label != label {
			t.Fatalf("suggestion %d = %q, want %q: %+v", i, suggestions[i].Label, label, suggestions)
		}
	}
}

func TestPostgresCompleteDoesNotEchoUnknownRelationPrefix(t *testing.T) {
	view := completionTestView("public")
	sql := "SELECT * FROM veraxasdwadqwd"
	result, err := (&Driver{}).Complete(context.Background(), completion.Request{
		SQL: sql, CursorOffset: len(sql),
		Metadata: view,
	})
	if err != nil {
		t.Fatal(err)
	}
	requireNoCompletion(t, result, "veraxasdwadqwd", "table")

	partialSQL := "SELECT * FROM us"
	partial, err := (&Driver{}).Complete(context.Background(), completion.Request{
		SQL: partialSQL, CursorOffset: len(partialSQL),
		Metadata: view,
	})
	if err != nil {
		t.Fatal(err)
	}
	requireCompletion(t, partial, "users", "table")
	requireNoCompletion(t, partial, "us", "table")
}

func TestPostgresCompletePreservesCTERelation(t *testing.T) {
	view := completionTestView("public")
	sql := "WITH recent_orders AS (SELECT * FROM users) SELECT * FROM recent"
	result, err := (&Driver{}).Complete(context.Background(), completion.Request{
		SQL: sql, CursorOffset: len(sql),
		Metadata: view,
	})
	if err != nil {
		t.Fatal(err)
	}
	requireCompletion(t, result, "recent_orders", "table")
}

func TestPostgresCompleteSelectAliasesByClause(t *testing.T) {
	driver := &Driver{}
	tests := []struct {
		name string
		sql  string
		want bool
	}{
		{name: "group by", sql: "SELECT id, SUM(id) AS total_amount FROM users GROUP BY ", want: true},
		{name: "order by", sql: "SELECT id, SUM(id) AS total_amount FROM users GROUP BY id ORDER BY ", want: true},
		{name: "having", sql: "SELECT id, SUM(id) AS total_amount FROM users GROUP BY id HAVING ", want: false},
		{name: "where", sql: "SELECT id, SUM(id) AS total_amount FROM users WHERE ", want: false},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			result, err := driver.Complete(context.Background(), completion.Request{
				SQL: test.sql, CursorOffset: len(test.sql), TriggerKind: completion.TriggerInvoked,
			})
			if err != nil {
				t.Fatal(err)
			}
			if test.want {
				requireCompletion(t, result, "total_amount", "column")
			} else {
				requireNoCompletion(t, result, "total_amount", "column")
			}
		})
	}
}

func TestPostgresCompleteInsideStandaloneCTE(t *testing.T) {
	driver := &Driver{}
	view := completionTestView("public")
	for _, trigger := range []completion.TriggerKind{completion.TriggerAutomatic, completion.TriggerInvoked} {
		for _, suffix := range []string{"", "\n-- block\n-- SELECT\n-- FROM users\n-- block"} {
			name := string(trigger)
			if suffix != "" {
				name += "/commented-outer"
			}
			t.Run(name, func(t *testing.T) {
				template := "WITH picked AS (\n  SELECT \n    |\n  FROM users\n)" + suffix
				cursor := strings.IndexByte(template, '|')
				sql := strings.Replace(template, "|", "", 1)
				result, err := driver.Complete(context.Background(), completion.Request{
					SQL: sql, CursorOffset: cursor, TriggerKind: trigger, Metadata: view,
				})
				if err != nil {
					t.Fatal(err)
				}
				requireCompletion(t, result, "id", "column")
				requireCompletion(t, result, "display name", "column")
			})
		}
	}
}

func TestPostgresCompleteCTERelationsAndProjectedColumns(t *testing.T) {
	driver := &Driver{}
	view := completionTestView("public")
	for _, trigger := range []completion.TriggerKind{completion.TriggerAutomatic, completion.TriggerInvoked} {
		for _, prefix := range []string{"", "pic"} {
			t.Run(string(trigger)+"/relation/"+prefix, func(t *testing.T) {
				sql := `WITH picked AS (SELECT id, "display name" AS amt FROM users) SELECT * FROM ` + prefix
				result, err := driver.Complete(context.Background(), completion.Request{
					SQL: sql, CursorOffset: len(sql), TriggerKind: trigger, Metadata: view,
				})
				if err != nil {
					t.Fatal(err)
				}
				requireCompletion(t, result, "picked", "table")
			})
		}
	}

	template := `WITH picked AS (SELECT id, "display name" AS amt FROM users) SELECT | FROM picked`
	cursor := strings.IndexByte(template, '|')
	sql := strings.Replace(template, "|", "", 1)
	result, err := driver.Complete(context.Background(), completion.Request{
		SQL: sql, CursorOffset: cursor, TriggerKind: completion.TriggerInvoked, Metadata: view,
	})
	if err != nil {
		t.Fatal(err)
	}
	requireCompletion(t, result, "id", "column")
	requireCompletion(t, result, "amt", "column")
	requireNoCompletion(t, result, "display name", "column")
}

func TestPostgresCompletionContextMatrix(t *testing.T) {
	driver := &Driver{}
	view := completionTestView("public")
	tests := []struct {
		name           string
		sql            string
		requireLabel   string
		requireKind    string
		firstKind      string
		excludeRoutine bool
	}{
		{name: "select list", sql: "SELECT | FROM users", requireLabel: "id", requireKind: "column", firstKind: "column"},
		{name: "select relation", sql: "SELECT * FROM |", requireLabel: "users", requireKind: "table", firstKind: "table", excludeRoutine: true},
		{name: "join relation", sql: "SELECT * FROM users u JOIN |", requireLabel: "Order Items", requireKind: "table", firstKind: "table", excludeRoutine: true},
		{name: "where expression", sql: "SELECT * FROM users WHERE |", requireLabel: "id", requireKind: "column", firstKind: "column"},
		{name: "order expression", sql: "SELECT * FROM users ORDER BY |", requireLabel: "id", requireKind: "column", firstKind: "column"},
		{name: "insert relation", sql: "INSERT INTO |", requireLabel: "users", requireKind: "table", firstKind: "table", excludeRoutine: true},
		{name: "insert columns", sql: "INSERT INTO users (|)", requireLabel: "id", requireKind: "column", firstKind: "column"},
		{name: "update relation", sql: "UPDATE | SET id = 1", requireLabel: "users", requireKind: "table", firstKind: "table", excludeRoutine: true},
		{name: "update columns", sql: "UPDATE users SET |", requireLabel: "id", requireKind: "column", firstKind: "column"},
		{name: "update predicate", sql: "UPDATE users SET id = 1 WHERE |", requireLabel: "id", requireKind: "column", firstKind: "column"},
		{name: "delete relation", sql: "DELETE FROM |", requireLabel: "users", requireKind: "table", firstKind: "table", excludeRoutine: true},
		{name: "delete predicate", sql: "DELETE FROM users WHERE |", requireLabel: "id", requireKind: "column", firstKind: "column"},
		{name: "alter relation", sql: "ALTER TABLE |", requireLabel: "users", requireKind: "table", firstKind: "table", excludeRoutine: true},
		{name: "alter action", sql: "ALTER TABLE users |", requireLabel: "ADD", requireKind: "keyword", excludeRoutine: true},
		{name: "alter add", sql: "ALTER TABLE users ADD |", requireLabel: "COLUMN", requireKind: "keyword", excludeRoutine: true},
		{name: "alter column name", sql: "ALTER TABLE users ADD COLUMN |", excludeRoutine: true},
		{name: "create table name", sql: "CREATE TABLE |", excludeRoutine: true},
		{name: "create index relation", sql: "CREATE INDEX users_idx ON |", requireLabel: "users", requireKind: "table", firstKind: "table", excludeRoutine: true},
		{name: "drop relation", sql: "DROP TABLE |", requireLabel: "users", requireKind: "table", firstKind: "table", excludeRoutine: true},
		{name: "truncate relation", sql: "TRUNCATE TABLE |", requireLabel: "users", requireKind: "table", firstKind: "table", excludeRoutine: true},
		{name: "comment relation", sql: "COMMENT ON TABLE |", requireLabel: "users", requireKind: "table", firstKind: "table", excludeRoutine: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			cursor := strings.IndexByte(test.sql, '|')
			sql := strings.Replace(test.sql, "|", "", 1)
			result, err := driver.Complete(context.Background(), completion.Request{
				SQL: sql, CursorOffset: cursor, Metadata: view,
			})
			if err != nil {
				t.Fatal(err)
			}
			if test.requireLabel != "" {
				requireCompletion(t, result, test.requireLabel, test.requireKind)
			}
			if test.firstKind != "" && (len(result.Suggestions) == 0 || result.Suggestions[0].Kind != test.firstKind) {
				t.Fatalf("first completion kind = %q, want %q: %+v", firstSuggestionKind(result), test.firstKind, result.Suggestions)
			}
			if test.excludeRoutine {
				requireNoSuggestionKinds(t, result, "function", "procedure")
			}
		})
	}
}

func completionTestView(ns string) *metadata.CompletionView {
	scope := completionTestScope(ns)
	return metadatatest.Build((&Driver{}).Tree(), metadatatest.Fixture{DefaultScope: scope, Objects: completionTestObjects(scope)})
}

func completionTestObjects(scope metadata.ScopePath) []metadata.Object {
	return []metadata.Object{
		{
			Ref: metadata.ObjectRef{Scope: scope, Kind: "table", Name: "users"},
			Relational: &metadata.RelationalDetail{Columns: []metadata.Column{
				{Name: "id", DataType: "bigint"},
				{Name: "display name", DataType: "unsupported;type"},
			}},
		},
		{
			Ref:        metadata.ObjectRef{Scope: scope, Kind: "table", Name: "Order Items"},
			Relational: &metadata.RelationalDetail{Columns: []metadata.Column{{Name: "id", DataType: "bigint"}}},
		},
	}
}

func completionTestScope(namespace string) metadata.ScopePath {
	return metadata.NewScopePath(
		metadata.ScopeSegment{Kind: "database", Name: "app"},
		metadata.ScopeSegment{Kind: "schema", Name: namespace},
	)
}

func requireCompletion(t *testing.T, result completion.Result, label, kind string) completion.Suggestion {
	t.Helper()
	for _, suggestion := range result.Suggestions {
		if suggestion.Label == label && suggestion.Kind == kind {
			return suggestion
		}
	}
	t.Fatalf("completion %q (%s) missing from %+v", label, kind, result.Suggestions)
	return completion.Suggestion{}
}

func requireNoCompletion(t *testing.T, result completion.Result, label, kind string) {
	t.Helper()
	for _, suggestion := range result.Suggestions {
		if suggestion.Label == label && suggestion.Kind == kind {
			t.Fatalf("unexpected completion %q (%s) in %+v", label, kind, result.Suggestions)
		}
	}
}

func firstSuggestionKind(result completion.Result) string {
	if len(result.Suggestions) == 0 {
		return ""
	}
	return result.Suggestions[0].Kind
}

func requireNoSuggestionKinds(t *testing.T, result completion.Result, kinds ...string) {
	t.Helper()
	excluded := make(map[string]bool, len(kinds))
	for _, kind := range kinds {
		excluded[kind] = true
	}
	for _, suggestion := range result.Suggestions {
		if excluded[suggestion.Kind] {
			t.Fatalf("unexpected %s completion %q in %+v", suggestion.Kind, suggestion.Label, result.Suggestions)
		}
	}
}

func TestPostgresCompleteQualifiesRelationsWithoutDefaultScope(t *testing.T) {
	driver := &Driver{}
	app := metadata.NewScopePath(metadata.ScopeSegment{Kind: "database", Name: "app"})
	sales := app.Child(metadata.ScopeSegment{Kind: "schema", Name: "Sales"})
	view := metadatatest.Build(driver.Tree(), metadatatest.Fixture{
		Refs: []metadata.ObjectRef{{Scope: sales, Kind: "table", Name: "Order Items"}},
	})
	sql := "SELECT * FROM "
	result, err := driver.Complete(context.Background(), completion.Request{
		SQL: sql, CursorOffset: len(sql), Metadata: view,
	})
	if err != nil {
		t.Fatal(err)
	}
	got := requireCompletion(t, result, "Order Items", "table")
	if got.InsertText != `"Sales"."Order Items"` {
		t.Fatalf("insert text = %q", got.InsertText)
	}
}

func TestPostgresCompleteUsesSessionCurrentScopeWithoutDefaultScope(t *testing.T) {
	driver := &Driver{}
	app := metadata.NewScopePath(metadata.ScopeSegment{Kind: "database", Name: "app"})
	sales := app.Child(metadata.ScopeSegment{Kind: "schema", Name: "Sales"})
	view := metadata.NewCompletionView(driver.Tree(), "", sales, map[metadata.ListingKey][]metadata.Child{
		{Parent: "", Folder: "databases"}:             {{Kind: "database", Name: "app", Current: true}},
		{Parent: app, Folder: "schemas"}:              {{Kind: "schema", Name: "Sales", Current: true}},
		{Parent: sales, Folder: "tables"}:             {{Kind: "table", Name: "Order Items"}},
		{Parent: sales, Folder: "views"}:              {},
		{Parent: sales, Folder: "materialized_views"}: {},
		{Parent: sales, Folder: "foreign_tables"}:     {},
	}, nil)
	sql := "SELECT * FROM "
	result, err := driver.Complete(context.Background(), completion.Request{
		SQL: sql, CursorOffset: len(sql), Metadata: view,
	})
	if err != nil {
		t.Fatal(err)
	}
	got := requireCompletion(t, result, "Order Items", "table")
	if got.InsertText != `"Order Items"` {
		t.Fatalf("insert text = %q", got.InsertText)
	}
}

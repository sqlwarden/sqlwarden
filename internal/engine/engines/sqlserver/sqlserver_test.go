package sqlserver

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	mssql "github.com/microsoft/go-mssqldb"

	"github.com/sqlwarden/internal/assert"
	"github.com/sqlwarden/internal/engine"
	"github.com/sqlwarden/internal/engine/classifier"
	"github.com/sqlwarden/internal/engine/connectionspectest"
	"github.com/sqlwarden/internal/engine/cursor"
	"github.com/sqlwarden/internal/engine/ddl"
	"github.com/sqlwarden/internal/engine/metadata"
	"github.com/testcontainers/testcontainers-go"
	tcmssql "github.com/testcontainers/testcontainers-go/modules/mssql"
)

var testDSN string

func TestMain(m *testing.M) {
	if connectionspectest.OnlyRequested() {
		os.Exit(m.Run())
	}
	ctx := context.Background()

	mssqlContainer, err := tcmssql.Run(ctx,
		"mcr.microsoft.com/mssql/server:2022-latest",
		tcmssql.WithAcceptEULA(),
		tcmssql.WithPassword("Warden!Test123"),
		// The server otherwise grows with the databases the tests create.
		testcontainers.WithEnv(map[string]string{"MSSQL_MEMORY_LIMIT_MB": "2048"}),
	)
	if err != nil {
		fmt.Fprintf(os.Stderr, "failed to start sqlserver container: %v\n", err)
		os.Exit(1)
	}

	connStr, err := mssqlContainer.ConnectionString(ctx)
	if err != nil {
		fmt.Fprintf(os.Stderr, "failed to get connection string: %v\n", err)
		_ = mssqlContainer.Terminate(ctx)
		os.Exit(1)
	}
	testDSN = connStr

	code := m.Run()

	_ = mssqlContainer.Terminate(ctx)
	os.Exit(code)
}

func newConnectedDriver(t *testing.T) *Driver {
	t.Helper()
	d := &Driver{}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := d.Connect(ctx, engine.ConnectionConfig{DSN: testDSN, Driver: "sqlserver"}); err != nil {
		t.Fatalf("Connect: %v", err)
	}
	t.Cleanup(func() { _ = d.Close() })
	return d
}

func TestConnectQueryExecute(t *testing.T) {
	d := newConnectedDriver(t)
	ctx := context.Background()

	rs, err := d.Query(ctx, "SELECT 1 AS n")
	if err != nil {
		t.Fatalf("Query: %v", err)
	}
	if len(rs.Rows) != 1 {
		t.Fatalf("want 1 row, got %d", len(rs.Rows))
	}

	if _, err := d.Execute(ctx, "CREATE TABLE dbo.warden_smoke (id INT NOT NULL)"); err != nil {
		t.Fatalf("Execute create: %v", err)
	}
	t.Cleanup(func() { _, _ = d.Execute(context.Background(), "DROP TABLE dbo.warden_smoke") })

	execRs, err := d.Execute(ctx, "INSERT INTO dbo.warden_smoke (id) VALUES (1), (2)")
	if err != nil {
		t.Fatalf("Execute insert: %v", err)
	}
	if execRs.RowsAffected == nil || *execRs.RowsAffected != 2 {
		t.Fatalf("want 2 rows affected, got %+v", execRs.RowsAffected)
	}
}

func TestQueryUsesTheLimitsOfTheConnection(t *testing.T) {
	ctx := context.Background()
	for reason, cfg := range map[string]engine.ConnectionConfig{
		cursor.TruncationReasonMaxRows:  {MaxResultRows: 1},
		cursor.TruncationReasonMaxBytes: {MaxResultBytes: 10},
	} {
		t.Run(reason, func(t *testing.T) {
			cfg.DSN, cfg.Driver = testDSN, "sqlserver"
			d := &Driver{}
			if err := d.Connect(ctx, cfg); err != nil {
				t.Fatal(err)
			}
			defer assert.Close(t, d)
			rs, err := d.Query(ctx, "SELECT 'aaaaaaaa' AS pad UNION ALL SELECT 'bbbbbbbb'")
			if err != nil {
				t.Fatal(err)
			}
			if len(rs.Rows) != 1 || rs.TruncationReason != reason {
				t.Fatalf("Query() = %d rows, %q, want one row, %q", len(rs.Rows), rs.TruncationReason, reason)
			}
		})
	}
}

func TestStartQueryCursor(t *testing.T) {
	d := newConnectedDriver(t)
	ctx := context.Background()

	c, err := d.StartQuery(ctx, cursor.QueryRequest{SQL: "SELECT 1 AS n UNION ALL SELECT 2"})
	if err != nil {
		t.Fatalf("StartQuery: %v", err)
	}
	defer assert.Close(t, c)

	total := 0
	for {
		rs, state, err := c.Fetch(ctx, cursor.ScanOptions{})
		if err != nil {
			t.Fatalf("Fetch: %v", err)
		}
		total += len(rs.Rows)
		if state.Exhausted {
			break
		}
	}
	if total != 2 {
		t.Fatalf("want 2 rows, got %d", total)
	}
}

func TestTransactionSavepointRollback(t *testing.T) {
	d := newConnectedDriver(t)
	ctx := context.Background()

	if _, err := d.Execute(ctx, "CREATE TABLE dbo.warden_tx (id INT NOT NULL)"); err != nil {
		t.Fatalf("create table: %v", err)
	}
	t.Cleanup(func() { _, _ = d.Execute(context.Background(), "DROP TABLE dbo.warden_tx") })

	if err := d.BeginTx(ctx); err != nil {
		t.Fatalf("BeginTx: %v", err)
	}
	defer func() { _ = d.Rollback(ctx) }()

	if _, err := d.Execute(ctx, "INSERT INTO dbo.warden_tx (id) VALUES (1)"); err != nil {
		t.Fatalf("insert 1: %v", err)
	}
	if err := d.Savepoint(ctx, "sqlwarden_sp_1"); err != nil {
		t.Fatalf("Savepoint: %v", err)
	}
	if _, err := d.Execute(ctx, "INSERT INTO dbo.warden_tx (id) VALUES (2)"); err != nil {
		t.Fatalf("insert 2: %v", err)
	}
	if err := d.RollbackToSavepoint(ctx, "sqlwarden_sp_1"); err != nil {
		t.Fatalf("RollbackToSavepoint: %v", err)
	}

	rs, err := d.Query(ctx, "SELECT COUNT(*) AS n FROM dbo.warden_tx")
	if err != nil {
		t.Fatalf("query: %v", err)
	}
	if len(rs.Rows) != 1 || rs.Rows[0][0].Integer != 1 {
		t.Fatalf("want count 1 (row 2 rolled back to savepoint), got rows=%v", rs.Rows)
	}
}

func TestRelationalObjectsColumnsAndIdentity(t *testing.T) {
	d := newConnectedDriver(t)
	ctx := context.Background()

	if _, err := d.Execute(ctx, `CREATE TABLE dbo.warden_rel (
		id INT IDENTITY(1,1) PRIMARY KEY,
		name NVARCHAR(100) NOT NULL,
		parent_id INT NULL,
		CONSTRAINT fk_warden_rel_parent FOREIGN KEY (parent_id) REFERENCES dbo.warden_rel(id)
	)`); err != nil {
		t.Fatalf("create table: %v", err)
	}
	t.Cleanup(func() { _, _ = d.Execute(context.Background(), "DROP TABLE dbo.warden_rel") })
	if _, err := d.Execute(ctx, "CREATE INDEX ix_warden_rel_name ON dbo.warden_rel(name)"); err != nil {
		t.Fatalf("create index: %v", err)
	}

	ref := metadata.ObjectRef{
		Scope: metadata.NewScopePath(metadata.ScopeSegment{Kind: "schema", Name: "dbo"}),
		Kind:  "table",
		Name:  "warden_rel",
	}
	objs, err := RelationalObjects(ctx, d.DB(), []metadata.ObjectRef{ref})
	if err != nil {
		t.Fatalf("RelationalObjects: %v", err)
	}
	if len(objs) != 1 {
		t.Fatalf("want 1 object, got %d", len(objs))
	}
	obj := objs[0]
	if len(obj.Relational.Columns) != 3 {
		t.Fatalf("want 3 columns, got %d", len(obj.Relational.Columns))
	}
	if len(obj.Relational.PrimaryKey) != 1 || obj.Relational.PrimaryKey[0] != "id" {
		t.Fatalf("want PK [id], got %+v", obj.Relational.PrimaryKey)
	}
	if len(obj.Relational.ForeignKeys) != 1 {
		t.Fatalf("want 1 FK, got %+v", obj.Relational.ForeignKeys)
	}
	if len(obj.Relational.Indexes) != 1 {
		t.Fatalf("want 1 secondary index, got %+v", obj.Relational.Indexes)
	}
	idCol := obj.Relational.Columns[0]
	if idCol.Attributes["identity"] != "1,1" {
		t.Fatalf("want identity attribute on id column, got %+v", idCol.Attributes)
	}
}

func TestRelationalObjectsIndexExcludesIncludedColumns(t *testing.T) {
	d := newConnectedDriver(t)
	ctx := context.Background()

	if _, err := d.Execute(ctx, `CREATE TABLE dbo.warden_rel_incl (
		id INT NOT NULL,
		a INT NOT NULL,
		b INT NOT NULL,
		c INT NOT NULL,
		e INT NOT NULL
	)`); err != nil {
		t.Fatalf("create table: %v", err)
	}
	t.Cleanup(func() { _, _ = d.Execute(context.Background(), "DROP TABLE dbo.warden_rel_incl") })
	if _, err := d.Execute(ctx, "CREATE INDEX ix_warden_rel_incl ON dbo.warden_rel_incl(a, b) INCLUDE (c, e)"); err != nil {
		t.Fatalf("create index: %v", err)
	}

	ref := metadata.ObjectRef{
		Scope: metadata.NewScopePath(metadata.ScopeSegment{Kind: "schema", Name: "dbo"}),
		Kind:  "table",
		Name:  "warden_rel_incl",
	}
	objs, err := RelationalObjects(ctx, d.DB(), []metadata.ObjectRef{ref})
	if err != nil {
		t.Fatalf("RelationalObjects: %v", err)
	}
	if len(objs) != 1 {
		t.Fatalf("want 1 object, got %d", len(objs))
	}
	obj := objs[0]
	if len(obj.Relational.Indexes) != 1 {
		t.Fatalf("want 1 secondary index, got %+v", obj.Relational.Indexes)
	}
	idx := obj.Relational.Indexes[0]
	if len(idx.Columns) != 2 || idx.Columns[0] != "a" || idx.Columns[1] != "b" {
		t.Fatalf("want key columns [a b], got %+v", idx.Columns)
	}
}

func TestRelationalObjectsEmptyRefsReturnsNilWithoutQuerying(t *testing.T) {
	ctx := context.Background()

	// nil db: any attempt to query would panic, proving the empty-refs guard
	// short-circuits before reaching the database.
	objs, err := RelationalObjects(ctx, nil, nil)
	if err != nil {
		t.Fatalf("RelationalObjects(nil refs): unexpected error: %v", err)
	}
	if objs != nil {
		t.Fatalf("want nil objects for empty refs, got %+v", objs)
	}

	objs, err = RelationalObjects(ctx, nil, []metadata.ObjectRef{})
	if err != nil {
		t.Fatalf("RelationalObjects(empty refs): unexpected error: %v", err)
	}
	if objs != nil {
		t.Fatalf("want nil objects for empty refs, got %+v", objs)
	}
}

func TestInspectObjectsTable(t *testing.T) {
	d := newConnectedDriver(t)
	ctx := context.Background()

	if _, err := d.Execute(ctx, "CREATE TABLE dbo.warden_dir (id INT PRIMARY KEY)"); err != nil {
		t.Fatalf("create table: %v", err)
	}
	t.Cleanup(func() { _, _ = d.Execute(context.Background(), "DROP TABLE dbo.warden_dir") })

	tableRef := metadata.ObjectRef{
		Scope: metadata.NewScopePath(metadata.ScopeSegment{Kind: "schema", Name: "dbo"}),
		Kind:  "table",
		Name:  "warden_dir",
	}

	objs, err := d.InspectObjects(ctx, []metadata.ObjectRef{tableRef})
	if err != nil {
		t.Fatalf("InspectObjects: %v", err)
	}
	if len(objs) != 1 || len(objs[0].Relational.Columns) != 1 {
		t.Fatalf("want 1 object with 1 column, got %+v", objs)
	}
}

func TestInspectDefinitionView(t *testing.T) {
	d := newConnectedDriver(t)
	ctx := context.Background()

	if _, err := d.Execute(ctx, "CREATE TABLE dbo.warden_def_t (id INT)"); err != nil {
		t.Fatalf("create table: %v", err)
	}
	t.Cleanup(func() {
		_, _ = d.Execute(context.Background(), "DROP VIEW dbo.warden_def_v; DROP TABLE dbo.warden_def_t")
	})
	if _, err := d.Execute(ctx, "CREATE VIEW dbo.warden_def_v AS SELECT id FROM dbo.warden_def_t"); err != nil {
		t.Fatalf("create view: %v", err)
	}

	ref := metadata.ObjectRef{
		Scope: metadata.NewScopePath(metadata.ScopeSegment{Kind: "schema", Name: "dbo"}),
		Kind:  "view",
		Name:  "warden_def_v",
	}
	desc, err := d.InspectDefinition(ctx, ref)
	if err != nil {
		t.Fatalf("InspectDefinition: %v", err)
	}
	if desc == nil || desc.Source == nil || desc.Source.Body == "" {
		t.Fatalf("want a non-empty definition, got %+v", desc)
	}
}

func TestInspectDefinitionTable(t *testing.T) {
	d := newConnectedDriver(t)
	ctx := context.Background()

	if _, err := d.Execute(ctx, `
CREATE TABLE dbo.warden_def_t2 (
	id INT IDENTITY(1,1) NOT NULL,
	label NVARCHAR(50) NOT NULL DEFAULT ('x'),
	CONSTRAINT PK_warden_def_t2 PRIMARY KEY (id)
)`); err != nil {
		t.Fatalf("create table: %v", err)
	}
	t.Cleanup(func() { _, _ = d.Execute(context.Background(), "DROP TABLE dbo.warden_def_t2") })

	ref := metadata.ObjectRef{
		Scope: metadata.NewScopePath(metadata.ScopeSegment{Kind: "schema", Name: "dbo"}),
		Kind:  "table",
		Name:  "warden_def_t2",
	}
	desc, err := d.InspectDefinition(ctx, ref)
	if err != nil {
		t.Fatalf("InspectDefinition: %v", err)
	}
	if desc == nil || desc.Title != "DDL" || desc.Source == nil {
		t.Fatalf("want a DDL descriptor, got %+v", desc)
	}
	body := desc.Source.Body
	if !strings.Contains(body, "CREATE TABLE") ||
		!strings.Contains(body, "IDENTITY(1, 1)") ||
		!strings.Contains(body, "PRIMARY KEY ([id])") ||
		!strings.Contains(body, "NOT NULL") {
		t.Fatalf("table DDL missing expected clauses: %s", body)
	}

	missing, err := d.InspectDefinition(ctx, metadata.ObjectRef{Scope: ref.Scope, Kind: "table", Name: "warden_def_nope"})
	if err != nil {
		t.Fatalf("InspectDefinition(missing): %v", err)
	}
	if missing != nil {
		t.Errorf("missing table should yield a nil descriptor, got %+v", missing)
	}
}

func TestInspectModulesObjectsAndDefinition(t *testing.T) {
	d := newConnectedDriver(t)
	ctx := context.Background()

	if _, err := d.Execute(ctx, "CREATE TABLE dbo.warden_mod_t (id INT)"); err != nil {
		t.Fatalf("create table: %v", err)
	}
	t.Cleanup(func() {
		_, _ = d.Execute(context.Background(), `
DROP TRIGGER dbo.warden_mod_trg;
DROP PROCEDURE dbo.warden_mod_proc;
DROP FUNCTION dbo.warden_mod_fn;
DROP TABLE dbo.warden_mod_t`)
	})
	if _, err := d.Execute(ctx, "CREATE PROCEDURE dbo.warden_mod_proc AS SELECT 1"); err != nil {
		t.Fatalf("create procedure: %v", err)
	}
	if _, err := d.Execute(ctx, "CREATE FUNCTION dbo.warden_mod_fn () RETURNS INT AS BEGIN RETURN 1 END"); err != nil {
		t.Fatalf("create function: %v", err)
	}
	if _, err := d.Execute(ctx, "CREATE TRIGGER dbo.warden_mod_trg ON dbo.warden_mod_t AFTER INSERT AS SELECT 1"); err != nil {
		t.Fatalf("create trigger: %v", err)
	}

	dbo := metadata.NewScopePath(metadata.ScopeSegment{Kind: "schema", Name: "dbo"})
	refs := []metadata.ObjectRef{
		{Scope: dbo, Kind: "procedure", Name: "warden_mod_proc"},
		{Scope: dbo, Kind: "function", Name: "warden_mod_fn"},
		{Scope: dbo, Kind: "trigger", Name: "warden_mod_trg"},
	}
	objs, err := d.InspectObjects(ctx, refs)
	if err != nil {
		t.Fatalf("InspectObjects: %v", err)
	}
	if len(objs) != 3 {
		t.Fatalf("want 3 module objects, got %d: %+v", len(objs), objs)
	}
	for _, obj := range objs {
		if len(obj.Descriptors) == 0 || obj.Descriptors[0].Kind != "fields" {
			t.Fatalf("want a fields descriptor for %s, got %+v", obj.Ref.Name, obj.Descriptors)
		}
	}

	for _, ref := range refs {
		desc, err := d.InspectDefinition(ctx, ref)
		if err != nil {
			t.Fatalf("InspectDefinition(%s): %v", ref.Name, err)
		}
		if desc == nil || desc.Source == nil || desc.Source.Body == "" {
			t.Fatalf("want a non-empty definition for %s, got %+v", ref.Name, desc)
		}
	}
}

func TestInspectRelationshipsInScope(t *testing.T) {
	d := newConnectedDriver(t)
	ctx := context.Background()

	if _, err := d.Execute(ctx, "CREATE TABLE dbo.warden_rel_parent (id INT NOT NULL PRIMARY KEY)"); err != nil {
		t.Fatalf("create parent: %v", err)
	}
	t.Cleanup(func() {
		_, _ = d.Execute(context.Background(), "DROP TABLE dbo.warden_rel_child; DROP TABLE dbo.warden_rel_parent")
	})
	if _, err := d.Execute(ctx, `
CREATE TABLE dbo.warden_rel_child (
	id INT NOT NULL PRIMARY KEY,
	parent_id INT NOT NULL,
	CONSTRAINT FK_warden_rel_child_parent FOREIGN KEY (parent_id) REFERENCES dbo.warden_rel_parent (id)
)`); err != nil {
		t.Fatalf("create child: %v", err)
	}

	scope := metadata.NewScopePath(metadata.ScopeSegment{Kind: "schema", Name: "dbo"})
	graph, err := d.InspectRelationshipsInScope(ctx, scope)
	if err != nil {
		t.Fatalf("InspectRelationshipsInScope: %v", err)
	}
	var found bool
	for _, rel := range graph.Relationships {
		if rel.Name != "FK_warden_rel_child_parent" {
			continue
		}
		found = true
		if rel.Source.Name != "warden_rel_child" || rel.References.Name != "warden_rel_parent" {
			t.Fatalf("unexpected relationship endpoints: %+v", rel)
		}
		if len(rel.Columns) != 1 || rel.Columns[0] != "parent_id" {
			t.Fatalf("unexpected FK columns: %+v", rel.Columns)
		}
		if len(rel.ReferencedColumns) != 1 || rel.ReferencedColumns[0] != "id" {
			t.Fatalf("unexpected referenced columns: %+v", rel.ReferencedColumns)
		}
	}
	if !found {
		t.Fatalf("expected FK_warden_rel_child_parent in %+v", graph.Relationships)
	}
}

func TestApplyDDLCreateAndDropTable(t *testing.T) {
	d := newConnectedDriver(t)
	ctx := context.Background()

	scope := metadata.NewScopePath(metadata.ScopeSegment{Kind: "schema", Name: "dbo"})
	req := ddl.Request{
		Operation: ddl.OperationCreateTable,
		Scope:     scope,
		Name:      "warden_ddl_t",
		Columns: []ddl.ColumnDefinition{
			{Name: "id", DataType: "int", PrimaryKey: true},
			{Name: "label", DataType: "varchar(255)", Nullable: true},
		},
	}
	if err := d.ApplyDDL(ctx, req); err != nil {
		t.Fatalf("ApplyDDL create: %v", err)
	}

	dropReq := ddl.Request{
		Operation: ddl.OperationDropObject,
		Ref: &metadata.ObjectRef{
			Scope: scope,
			Kind:  "table",
			Name:  "warden_ddl_t",
		},
	}
	if err := d.ApplyDDL(ctx, dropReq); err != nil {
		t.Fatalf("ApplyDDL drop: %v", err)
	}
}

func TestApplyDDLRenameAndDropColumn(t *testing.T) {
	d := newConnectedDriver(t)
	ctx := context.Background()

	scope := metadata.NewScopePath(metadata.ScopeSegment{Kind: "schema", Name: "dbo"})
	createReq := ddl.Request{
		Operation: ddl.OperationCreateTable,
		Scope:     scope,
		Name:      "warden_ddl_rename_t",
		Columns: []ddl.ColumnDefinition{
			{Name: "id", DataType: "int", PrimaryKey: true},
			{Name: "old_label", DataType: "varchar(255)", Nullable: true},
			{Name: "extra", DataType: "varchar(255)", Nullable: true},
		},
	}
	if err := d.ApplyDDL(ctx, createReq); err != nil {
		t.Fatalf("ApplyDDL create: %v", err)
	}
	t.Cleanup(func() {
		_, _ = d.Execute(context.Background(), "DROP TABLE dbo.warden_ddl_rename_t")
	})

	tableRef := &metadata.ObjectRef{
		Scope: scope,
		Kind:  "table",
		Name:  "warden_ddl_rename_t",
	}

	renameReq := ddl.Request{
		Operation: ddl.OperationRenameColumn,
		Ref:       tableRef,
		Name:      "old_label",
		NewName:   "new_label",
	}
	if err := d.ApplyDDL(ctx, renameReq); err != nil {
		t.Fatalf("ApplyDDL rename column: %v", err)
	}

	rs, err := d.Query(ctx, "SELECT new_label FROM dbo.warden_ddl_rename_t")
	if err != nil {
		t.Fatalf("query renamed column: %v", err)
	}
	if rs == nil {
		t.Fatalf("want a result set for renamed column")
	}

	dropColumnReq := ddl.Request{
		Operation: ddl.OperationDropColumn,
		Ref:       tableRef,
		Name:      "extra",
	}
	if err := d.ApplyDDL(ctx, dropColumnReq); err != nil {
		t.Fatalf("ApplyDDL drop column: %v", err)
	}

	if _, err := d.Query(ctx, "SELECT extra FROM dbo.warden_ddl_rename_t"); err == nil {
		t.Fatalf("want error querying dropped column, got none")
	}
}

func TestSqlServerSQLLiteralEscape(t *testing.T) {
	cases := map[string]string{
		"O'Brien":                  "O''Brien",
		"foo'; DROP TABLE bar; --": "foo''; DROP TABLE bar; --",
		"no quotes here":           "no quotes here",
		"''":                       "''''",
		"trailing'":                "trailing''",
	}
	for input, want := range cases {
		if got := sqlServerSQLLiteralEscape(input); got != want {
			t.Fatalf("sqlServerSQLLiteralEscape(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestSqlServerDDLSQLRenameColumnEscapesQuotes(t *testing.T) {
	request := ddl.Request{
		Operation: ddl.OperationRenameColumn,
		Ref: &metadata.ObjectRef{
			Scope: metadata.NewScopePath(metadata.ScopeSegment{Kind: "schema", Name: "db'o"}),
			Kind:  "table",
			Name:  "tab'le",
		},
		Name:    "old'; DROP TABLE bar; --",
		NewName: "new'label",
	}

	statement, err := sqlServerDDLSQL(request)
	if err != nil {
		t.Fatalf("sqlServerDDLSQL: %v", err)
	}

	want := "EXEC sp_rename 'db''o.tab''le.old''; DROP TABLE bar; --', 'new''label', 'COLUMN'"
	if statement != want {
		t.Fatalf("sqlServerDDLSQL rename statement =\n%q\nwant\n%q", statement, want)
	}

	// Every raw single quote from the untrusted inputs must appear doubled in
	// the generated statement and nowhere as an unescaped quote that could
	// close a string literal early.
	if strings.Contains(statement, "db'o") || strings.Contains(statement, "tab'le") ||
		strings.Contains(statement, "old'; DROP") || strings.Contains(statement, "new'label") {
		t.Fatalf("sqlServerDDLSQL rename statement contains an unescaped quote: %q", statement)
	}
}

// Every form here creates a table on the server, so none may count as a read.
func TestSelectIntoCreatesTableAndIsNoRead(t *testing.T) {
	d := newConnectedDriver(t)
	ctx := context.Background()
	// The driver drops temporary tables when a connection returns to the pool.
	conn, err := d.db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer assert.Close(t, conn)
	for _, tt := range []struct{ table, sql string }{
		{"into_plain", "SELECT 1 AS n INTO into_plain"},
		{"into_cte", "WITH p AS (SELECT 1 AS n) SELECT n INTO into_cte FROM p"},
		{"into_union", "SELECT 1 AS n INTO into_union UNION ALL SELECT 2"},
		{"#into_temp", "SELECT 1 AS n INTO #into_temp"},
		{"##into_temp", "SELECT 1 AS n INTO ##into_temp"},
		{"into_script", "SELECT 1; SELECT 1 AS n INTO into_script"},
		{"into_block", "BEGIN SELECT 1 AS n INTO into_block END"},
		{"into_if", "IF 1 = 1 SELECT 1 AS n INTO into_if"},
		{"into_comment", "SELECT 1 AS n/**/INTO/* x */into_comment"},
		{"into_nbsp", "SELECT 1 AS n\u00a0INTO\u00a0into_nbsp"},
		{"into_return", "SELECT 1 AS n -- note\rINTO into_return"},
	} {
		classified, err := d.Classify(ctx, classifier.Request{SQL: tt.sql})
		if err != nil || classified.Kind == classifier.KindDQL {
			t.Errorf("Classify(%q) = %+v, %v, want no read", tt.sql, classified, err)
		}
		if _, err := conn.ExecContext(ctx, tt.sql); err != nil {
			t.Fatalf("%q: %v", tt.sql, err)
		}
		if _, err := conn.ExecContext(ctx, "DROP TABLE "+tt.table); err != nil {
			t.Errorf("%q did not create %s: %v", tt.sql, tt.table, err)
		}
	}
}

// Every form here runs the SQL in EXEC, so none may count as a plain insert.
func TestInsertExecRunsAnySQL(t *testing.T) {
	d := newConnectedDriver(t)
	ctx := context.Background()
	exec := func(sql string) {
		t.Helper()
		if _, err := d.db.ExecContext(ctx, sql); err != nil {
			t.Fatalf("%q: %v", sql, err)
		}
	}
	exec("CREATE TABLE exec_log (line VARCHAR(99))")
	exec("CREATE PROCEDURE drop_exec_prices AS DROP TABLE exec_prices")
	exec("EXEC sp_addlinkedserver @server = 'exec_other', @srvproduct = '', @provider = 'MSOLEDBSQL', @datasrc = 'localhost', @provstr = 'TrustServerCertificate=yes;Encrypt=no'")
	exec("EXEC sp_addlinkedsrvlogin 'exec_other', 'false', NULL, 'sa', 'Warden!Test123'")
	exec("EXEC sp_serveroption 'exec_other', 'rpc out', 'true'")
	// Without this, the insert needs a distributed transaction.
	exec("EXEC sp_serveroption 'exec_other', 'remote proc transaction promotion', 'false'")
	t.Cleanup(func() {
		_, _ = d.db.ExecContext(context.Background(), "EXEC sp_dropserver 'exec_other', 'droplogins'; DROP PROCEDURE drop_exec_prices; DROP TABLE exec_log; DROP TABLE IF EXISTS exec_prices")
	})
	for _, sql := range []string{
		"INSERT INTO exec_log EXEC('DROP TABLE exec_prices')",
		"INSERT exec_log(line)EXECUTE(N'DROP'+' TABLE exec_prices')",
		"DECLARE @sql VARCHAR(99) = 'DROP TABLE exec_prices'; INSERT INTO exec_log EXEC(@sql)",
		"INSERT INTO exec_log EXEC drop_exec_prices",
		"INSERT INTO exec_log EXEC sp_executesql N'DROP TABLE exec_prices'",
		"INSERT INTO exec_log EXEC('DROP TABLE master.dbo.exec_prices') AT exec_other",
		"WITH p AS (SELECT 1 AS n) INSERT INTO exec_log EXEC('DROP TABLE exec_prices')",
		"SELECT 1; INSERT INTO exec_log EXEC('DROP TABLE exec_prices')",
		"BEGIN INSERT INTO exec_log EXEC('DROP TABLE exec_prices') END",
		"INSERT\u00a0INTO exec_log -- note\rEXEC\x00('DROP TABLE exec_prices')",
	} {
		classified, err := d.Classify(ctx, classifier.Request{SQL: sql})
		if err != nil || classified.Kind != classifier.KindUnknown {
			t.Errorf("Classify(%q) = %+v, %v, want unknown", sql, classified, err)
		}
		exec("CREATE TABLE exec_prices (id INT)")
		exec(sql)
		var left int
		if err := d.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM sys.tables WHERE name = 'exec_prices'").Scan(&left); err != nil {
			t.Fatal(err)
		}
		if left != 0 {
			t.Errorf("%q did not run the SQL in EXEC", sql)
			exec("DROP TABLE exec_prices")
		}
	}
}

// lockProbe runs a statement on one connection and tries a write on another.
type lockProbe struct {
	reader, writer *sql.Conn
}

// newLockProbe creates the table hint_prices with the ids 1 to 1000.
func newLockProbe(t *testing.T, d *Driver) lockProbe {
	t.Helper()
	ctx := context.Background()
	open := func(setup string) *sql.Conn {
		conn, err := d.db.Conn(ctx)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = conn.Close() })
		if _, err := conn.ExecContext(ctx, setup); err != nil {
			t.Fatalf("%q: %v", setup, err)
		}
		return conn
	}
	t.Cleanup(func() { _, _ = d.db.ExecContext(context.Background(), "DROP TABLE hint_prices") })
	return lockProbe{
		reader: open("CREATE TABLE hint_prices (id INT PRIMARY KEY, pad CHAR(4000) NOT NULL DEFAULT 'x'); " +
			"INSERT INTO hint_prices (id) SELECT TOP (1000) ROW_NUMBER() OVER (ORDER BY (SELECT 1)) FROM sys.all_columns"),
		writer: open("SET LOCK_TIMEOUT 50"),
	}
}

func (p lockProbe) blocked(t *testing.T, id int) bool {
	t.Helper()
	_, err := p.writer.ExecContext(context.Background(), "UPDATE hint_prices SET pad = 'y' WHERE id = @p1", id)
	var serverErr mssql.Error
	const lockTimeout = 1222
	if err != nil && (!errors.As(err, &serverErr) || serverErr.Number != lockTimeout) {
		t.Fatalf("write: %v", err)
	}
	return err != nil
}

// lockedAfter reports whether a write is blocked after query ended in an open
// transaction.
func (p lockProbe) lockedAfter(t *testing.T, query string) bool {
	t.Helper()
	tx, err := p.reader.BeginTx(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(context.Background(), query); err != nil {
		t.Fatalf("%q: %v", query, err)
	}
	return p.blocked(t, 1)
}

// lockedDuring reports whether a write to the last row is blocked while only the
// first row of query was read. Its result must not fit in network buffers.
func (p lockProbe) lockedDuring(t *testing.T, query string) bool {
	t.Helper()
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	rows, err := p.reader.QueryContext(ctx, query)
	if err != nil {
		t.Fatalf("%q: %v", query, err)
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		t.Fatalf("%q returned no row: %v", query, rows.Err())
	}
	return p.blocked(t, 1000)
}

// A statement that keeps others from changing the data is no read.
func TestTableHintsLockLikeTheyAreClassified(t *testing.T) {
	d := newConnectedDriver(t)
	probe := newLockProbe(t, d)
	for _, from := range []string{
		"hint_prices", "hint_prices (NOLOCK)", "hint_prices WITH (READCOMMITTEDLOCK)", "hint_prices WITH (READPAST, ROWLOCK)",
		"hint_prices WITH (PAGLOCK, INDEX(1))", "hint_prices WITH (FORCESCAN, NOWAIT)", "hint_prices WITH (KEEPIDENTITY, KEEPDEFAULTS)",

		"hint_prices WITH (TABLOCKX)", "hint_prices WITH (UPDLOCK)", "hint_prices WITH (ROWLOCK XLOCK)",
		"hint_prices WITH (HOLDLOCK)", "hint_prices WITH (SERIALIZABLE)", "hint_prices WITH (REPEATABLEREAD)",
		"hint_prices (UPDLOCK)", "hint_prices ((XLOCK)) AS p", "hint_prices AS p (UPDLOCK)", "hint_prices ([UPDLOCK])",
		"hint_prices\x00WITH\x00(UPDLOCK)", "(SELECT * FROM hint_prices WITH (UPDLOCK)) AS p",
	} {
		sql := "SELECT id, pad FROM " + from
		classified, err := d.Classify(context.Background(), classifier.Request{SQL: sql})
		if err != nil {
			t.Fatal(err)
		}
		if got, isRead := probe.lockedAfter(t, sql), classified.Kind == classifier.KindDQL; got == isRead {
			t.Errorf("%q: locks others out = %v, classified as %v", sql, got, classified.Kind)
		}
	}

	// TABLOCK locks the table only until the statement ends, but a half-read
	// result keeps the statement running.
	const wide = "SELECT id, REPLICATE(CAST(pad AS VARCHAR(MAX)), 20) FROM hint_prices"
	if probe.lockedDuring(t, wide) {
		t.Error("a half-read plain read blocks a write to another row")
	}
	if tablock := wide + " WITH (TABLOCK)"; probe.lockedAfter(t, tablock) || !probe.lockedDuring(t, tablock) {
		t.Error("TABLOCK must block writes while the read runs, and only then")
	}
}

// OPENQUERY runs its text on another server, here a link back to the same one.
func TestOpenQueryChangesDataAndIsNoRead(t *testing.T) {
	d := newConnectedDriver(t)
	ctx := context.Background()
	for _, sql := range []string{
		"CREATE TABLE master.dbo.linked_orders (id INT)",
		"INSERT INTO master.dbo.linked_orders VALUES (1)",
		"EXEC sp_addlinkedserver @server = 'other', @srvproduct = '', @provider = 'MSOLEDBSQL', @datasrc = 'localhost', @provstr = 'TrustServerCertificate=yes;Encrypt=no'",
		"EXEC sp_addlinkedsrvlogin 'other', 'false', NULL, 'sa', 'Warden!Test123'",
	} {
		if _, err := d.db.ExecContext(ctx, sql); err != nil {
			t.Fatalf("%q: %v", sql, err)
		}
	}
	t.Cleanup(func() {
		_, _ = d.db.ExecContext(context.Background(), "EXEC sp_dropserver 'other', 'droplogins'; DROP TABLE master.dbo.linked_orders")
	})
	sql := "SELECT * FROM OPENQUERY(other, 'SET NOCOUNT ON; DELETE FROM master.dbo.linked_orders; COMMIT; SELECT 1 AS n')"
	classified, err := d.Classify(ctx, classifier.Request{SQL: sql})
	if err != nil || classified.Kind != classifier.KindUnknown {
		t.Errorf("Classify() = %+v, %v, want unknown", classified, err)
	}
	if rs, err := d.Query(ctx, sql); err != nil || len(rs.Rows) != 1 {
		t.Fatalf("Query() = %+v, %v, want one row", rs, err)
	}
	left, err := d.Query(ctx, "SELECT id FROM master.dbo.linked_orders")
	if err != nil || len(left.Rows) != 0 {
		t.Fatalf("rows after OPENQUERY = %+v, %v, want none", left, err)
	}
}

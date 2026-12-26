package sqlserver

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"github.com/sqlwarden/internal/engine/metadata"
	"github.com/sqlwarden/internal/engine/metadata/build"
)

// ModuleObjects returns a fields descriptor for each procedure/function/trigger
// ref. The canonical T-SQL body is served on demand by InspectDefinition, so it
// is deliberately not inlined here.
func ModuleObjects(ctx context.Context, db metadata.Querier, refs []metadata.ObjectRef) ([]metadata.Object, error) {
	if len(refs) == 0 {
		return nil, nil
	}
	values, args := sqlServerValuesFilter(refs)
	q := `
SELECT s.name, o.name, o.type, p.name
FROM sys.objects o
JOIN sys.schemas s ON s.schema_id = o.schema_id
LEFT JOIN sys.objects p ON p.object_id = o.parent_object_id
JOIN (VALUES ` + values + `) AS f(schema_name, object_name) ON f.schema_name = s.name AND f.object_name = o.name`
	rows, err := db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("sqlserver: module detail: %w", err)
	}
	defer rows.Close()
	type moduleRow struct {
		typ    string
		parent sql.NullString
	}
	byName := make(map[string]moduleRow, len(refs))
	for rows.Next() {
		var schema, name, typ string
		var parent sql.NullString
		if err := rows.Scan(&schema, &name, &typ, &parent); err != nil {
			return nil, fmt.Errorf("sqlserver: module detail scan: %w", err)
		}
		byName[schema+"\x00"+name] = moduleRow{typ: strings.TrimSpace(typ), parent: parent}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("sqlserver: module detail rows: %w", err)
	}
	out := make([]metadata.Object, 0, len(refs))
	for _, ref := range refs {
		row, ok := byName[ref.Scope.Name("schema")+"\x00"+ref.Name]
		if !ok {
			continue
		}
		title := "Routine"
		var fields []metadata.Field
		switch row.typ {
		case "TR":
			title = "Trigger"
			if row.parent.Valid {
				fields = append(fields, metadata.Field{Name: "Table", Value: row.parent.String})
			}
		case "P":
			fields = append(fields, metadata.Field{Name: "Type", Value: "Stored Procedure"})
		case "FN":
			fields = append(fields, metadata.Field{Name: "Type", Value: "Scalar Function"})
		case "IF", "TF":
			fields = append(fields, metadata.Field{Name: "Type", Value: "Table-Valued Function"})
		}
		out = append(out, metadata.Object{
			Ref:         ref,
			Descriptors: []metadata.Descriptor{{Kind: "fields", Title: title, Fields: fields}},
		})
	}
	return out, nil
}

// sqlServerValuesFilter builds a T-SQL VALUES derived-table filter, since
// SQL Server has no row-value IN clause ("WHERE (a,b) IN ((@p1,@p2),...)" is
// not valid T-SQL, unlike MySQL/Postgres). Callers JOIN the result against
// this derived table instead of using it in a WHERE ... IN.
func sqlServerValuesFilter(refs []metadata.ObjectRef) (string, []any) {
	var sb strings.Builder
	args := make([]any, 0, len(refs)*2)
	for i, ref := range refs {
		if i > 0 {
			sb.WriteString(", ")
		}
		sb.WriteString(fmt.Sprintf("(@p%d, @p%d)", len(args)+1, len(args)+2))
		args = append(args, ref.Scope.Name("schema"), ref.Name)
	}
	return sb.String(), args
}

// RelationalObjects fetches full column/PK/FK/index detail for tables and
// views named in refs.
func RelationalObjects(ctx context.Context, db metadata.Querier, refs []metadata.ObjectRef) ([]metadata.Object, error) {
	if len(refs) == 0 {
		return nil, nil
	}
	refByName := make(map[string]metadata.ObjectRef, len(refs))
	for _, ref := range refs {
		refByName[ref.Scope.Name("schema")+"\x00"+ref.Name] = ref
	}
	refFor := func(schema, name string) metadata.ObjectRef {
		return refByName[schema+"\x00"+name]
	}

	b := build.NewRelational()

	values, args := sqlServerValuesFilter(refs)
	queries := relationalQueries{db: db, b: b, refFor: refFor, values: values, args: args}
	if err := queries.addColumns(ctx); err != nil {
		return nil, err
	}
	if err := queries.addPrimaryKeys(ctx); err != nil {
		return nil, err
	}
	if err := queries.addForeignKeys(ctx); err != nil {
		return nil, err
	}
	if err := queries.addIndexes(ctx); err != nil {
		return nil, err
	}

	return b.Build(), nil
}

// relationalQueries adds table and view detail to b, one catalog query at a
// time. refFor maps a scanned schema and relation name to the requested ref.
type relationalQueries struct {
	db     metadata.Querier
	b      *build.RelationalBuilder
	refFor func(schema, name string) metadata.ObjectRef
	values string
	args   []any
}

func (q relationalQueries) addColumns(ctx context.Context) error {
	colQ := `
SELECT f.schema_name, f.object_name, c.name, ty.name, c.max_length, c.precision, c.scale, c.is_nullable,
       c.column_id, dc.definition, c.is_identity, ic.seed_value, ic.increment_value, cc.definition
FROM sys.columns c
JOIN sys.objects o ON o.object_id = c.object_id
JOIN sys.schemas s ON s.schema_id = o.schema_id
JOIN (VALUES ` + q.values + `) AS f(schema_name, object_name) ON f.schema_name = s.name AND f.object_name = o.name
JOIN sys.types ty ON ty.user_type_id = c.user_type_id
LEFT JOIN sys.default_constraints dc ON dc.object_id = c.default_object_id
LEFT JOIN sys.identity_columns ic ON ic.object_id = c.object_id AND ic.column_id = c.column_id
LEFT JOIN sys.computed_columns cc ON cc.object_id = c.object_id AND cc.column_id = c.column_id
WHERE o.type IN ('U', 'V', 'ET')
ORDER BY s.name, o.name, c.column_id`
	rows, err := q.db.QueryContext(ctx, colQ, q.args...)
	if err != nil {
		return fmt.Errorf("sqlserver: object columns: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var schema, table, col, typeName string
		var maxLength int
		var precision, scale int
		var nullable bool
		var ordinal int
		var def, computedDef sql.NullString
		var isIdentity bool
		var seed, increment sql.NullInt64
		if err := rows.Scan(&schema, &table, &col, &typeName, &maxLength, &precision, &scale,
			&nullable, &ordinal, &def, &isIdentity, &seed, &increment, &computedDef); err != nil {
			return fmt.Errorf("sqlserver: object columns scan: %w", err)
		}
		c := metadata.Column{
			Name:     col,
			DataType: sqlServerFormatType(typeName, maxLength, precision, scale),
			Nullable: nullable,
			Ordinal:  ordinal,
		}
		if def.Valid {
			v := def.String
			c.Default = &v
		}
		if isIdentity && seed.Valid && increment.Valid {
			setColumnAttr(&c, "identity", fmt.Sprintf("%d,%d", seed.Int64, increment.Int64))
		}
		if computedDef.Valid {
			setColumnAttr(&c, "computed", computedDef.String)
		}
		q.b.AddColumn(q.refFor(schema, table), c)
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("sqlserver: object columns rows: %w", err)
	}
	return nil
}

func (q relationalQueries) addPrimaryKeys(ctx context.Context) error {
	pkQ := `
SELECT f.schema_name, f.object_name, col.name
FROM sys.key_constraints kc
JOIN sys.objects o ON o.object_id = kc.parent_object_id
JOIN sys.schemas s ON s.schema_id = o.schema_id
JOIN sys.index_columns ic ON ic.object_id = kc.parent_object_id AND ic.index_id = kc.unique_index_id
JOIN sys.columns col ON col.object_id = ic.object_id AND col.column_id = ic.column_id
JOIN (VALUES ` + q.values + `) AS f(schema_name, object_name) ON f.schema_name = s.name AND f.object_name = o.name
WHERE kc.type = 'PK'
ORDER BY s.name, o.name, ic.key_ordinal`
	rows, err := q.db.QueryContext(ctx, pkQ, q.args...)
	if err != nil {
		return fmt.Errorf("sqlserver: object pk: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var schema, table, col string
		if err := rows.Scan(&schema, &table, &col); err != nil {
			return fmt.Errorf("sqlserver: object pk scan: %w", err)
		}
		q.b.AddPrimaryKeyColumn(q.refFor(schema, table), col)
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("sqlserver: object pk rows: %w", err)
	}
	return nil
}

func (q relationalQueries) addForeignKeys(ctx context.Context) error {
	fkQ := `
SELECT f.schema_name, f.object_name, fk.name, col.name, rs.name, ro.name, rcol.name
FROM sys.foreign_keys fk
JOIN sys.foreign_key_columns fkc ON fkc.constraint_object_id = fk.object_id
JOIN sys.objects o ON o.object_id = fk.parent_object_id
JOIN sys.schemas s ON s.schema_id = o.schema_id
JOIN sys.columns col ON col.object_id = fkc.parent_object_id AND col.column_id = fkc.parent_column_id
JOIN sys.objects ro ON ro.object_id = fk.referenced_object_id
JOIN sys.schemas rs ON rs.schema_id = ro.schema_id
JOIN sys.columns rcol ON rcol.object_id = fkc.referenced_object_id AND rcol.column_id = fkc.referenced_column_id
JOIN (VALUES ` + q.values + `) AS f(schema_name, object_name) ON f.schema_name = s.name AND f.object_name = o.name
ORDER BY s.name, o.name, fk.name, fkc.constraint_column_id`
	rows, err := q.db.QueryContext(ctx, fkQ, q.args...)
	if err != nil {
		return fmt.Errorf("sqlserver: object fk: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var schema, table, name, col, refSchema, refTable, refCol string
		if err := rows.Scan(&schema, &table, &name, &col, &refSchema, &refTable, &refCol); err != nil {
			return fmt.Errorf("sqlserver: object fk scan: %w", err)
		}
		q.b.AddForeignKeyColumn(q.refFor(schema, table), name, col,
			metadata.ObjectRef{Scope: q.refFor(schema, table).Scope.With("schema", refSchema), Kind: "table", Name: refTable}, refCol)
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("sqlserver: object fk rows: %w", err)
	}
	return nil
}

func (q relationalQueries) addIndexes(ctx context.Context) error {
	idxQ := `
SELECT f.schema_name, f.object_name, i.name, i.is_unique, col.name, ic.key_ordinal
FROM sys.indexes i
JOIN sys.objects o ON o.object_id = i.object_id
JOIN sys.schemas s ON s.schema_id = o.schema_id
JOIN sys.index_columns ic ON ic.object_id = i.object_id AND ic.index_id = i.index_id
JOIN sys.columns col ON col.object_id = ic.object_id AND col.column_id = ic.column_id
JOIN (VALUES ` + q.values + `) AS f(schema_name, object_name) ON f.schema_name = s.name AND f.object_name = o.name
WHERE i.is_primary_key = 0 AND i.name IS NOT NULL AND ic.is_included_column = 0
ORDER BY s.name, o.name, i.name, ic.key_ordinal`
	rows, err := q.db.QueryContext(ctx, idxQ, q.args...)
	if err != nil {
		return fmt.Errorf("sqlserver: object indexes: %w", err)
	}
	defer rows.Close()
	type idxKey struct{ schema, table, name string }
	indexes := map[idxKey]*metadata.SecondaryIndex{}
	var indexOrder []idxKey
	for rows.Next() {
		var schema, table, name, col string
		var unique bool
		var ordinal int
		if err := rows.Scan(&schema, &table, &name, &unique, &col, &ordinal); err != nil {
			return fmt.Errorf("sqlserver: object index scan: %w", err)
		}
		key := idxKey{schema: schema, table: table, name: name}
		ix, ok := indexes[key]
		if !ok {
			ix = &metadata.SecondaryIndex{Name: name, Unique: unique}
			indexes[key] = ix
			indexOrder = append(indexOrder, key)
		}
		ix.Columns = append(ix.Columns, col)
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("sqlserver: object index rows: %w", err)
	}
	for _, key := range indexOrder {
		q.b.AddIndex(q.refFor(key.schema, key.table), *indexes[key])
	}
	return nil
}

// sqlServerFormatType renders a sys.types name plus length/precision/scale
// into a human-readable T-SQL type string (e.g. "nvarchar(100)",
// "decimal(10,2)"). maxLength of -1 means MAX (nvarchar(max), varbinary(max)).
func sqlServerFormatType(name string, maxLength, precision, scale int) string {
	switch name {
	case "nvarchar", "nchar":
		if maxLength == -1 {
			return name + "(max)"
		}
		return fmt.Sprintf("%s(%d)", name, maxLength/2)
	case "varchar", "char", "varbinary", "binary":
		if maxLength == -1 {
			return name + "(max)"
		}
		return fmt.Sprintf("%s(%d)", name, maxLength)
	case "decimal", "numeric":
		return fmt.Sprintf("%s(%d,%d)", name, precision, scale)
	default:
		return name
	}
}

func setColumnAttr(c *metadata.Column, key, value string) {
	if value == "" {
		return
	}
	if c.Attributes == nil {
		c.Attributes = map[string]any{}
	}
	c.Attributes[key] = value
}

func sqlServerQuoteIdent(s string) string {
	return "[" + strings.ReplaceAll(s, "]", "]]") + "]"
}

func sqlServerQuoteQualified(schema, name string) string {
	return sqlServerQuoteIdent(schema) + "." + sqlServerQuoteIdent(name)
}

package query

import (
	"context"
	"errors"

	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/engine/metadata"
	"github.com/sqlwarden/internal/engine/statement"
	"github.com/sqlwarden/internal/execution"
)

// Errors of statement generation. The first concerns the engine, the second one
// kind of object.
var (
	ErrStatementsUnsupported = errors.New("query: statement generation is not supported by this driver")
	ErrStatementUnsupported  = errors.New("query: statement is not supported for this object")
)

// StatementError reports a statement the generator could not build. Its
// message comes from the generator and names no row values.
type StatementError struct {
	Err error
}

func (e *StatementError) Error() string { return e.Err.Error() }
func (e *StatementError) Unwrap() error { return e.Err }

// GenerateStatementInput asks for a statement template for an object.
type GenerateStatementInput struct {
	Ref       access.ConnRef
	ID        execution.SessionID
	Operation statement.Operation
	Object    metadata.ObjectRef
}

// GenerateStatement renders a statement for one object, described from the
// cache or the database session.
func (s *Service) GenerateStatement(ctx context.Context, p access.Principal, in GenerateStatementInput) (string, error) {
	ref := in.Ref
	id := in.ID
	operation := in.Operation
	object := in.Object

	req, err := s.authorizeSchema(ctx, p, ref, id)
	if err != nil {
		return "", err
	}
	generator, ok := s.deps.Engines.StatementGenerator(req.conn.Driver)
	if !ok {
		return "", ErrStatementsUnsupported
	}
	if !generator.StatementSpec().Supports(object.Kind, operation) {
		return "", ErrStatementUnsupported
	}
	objects, err := s.schemaObjects(ctx, req, []metadata.ObjectRef{object})
	if err != nil {
		return "", err
	}
	if len(objects) != 1 || objects[0].Ref != object {
		return "", ErrSchemaObjectNotFound
	}
	generated, err := generator.Generate(statement.Request{Operation: operation, Object: objects[0]})
	if err != nil {
		return "", &StatementError{Err: err}
	}
	return generated, nil
}

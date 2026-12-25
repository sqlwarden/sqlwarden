package engine

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/sqlwarden/internal/engine/classifier"
	"github.com/sqlwarden/internal/engine/cursor"
)

// stalledTarget is a target that stops answering while a transaction starts or
// ends. Only the context of the transaction frees the driver.
type stalledTarget struct {
	driver.Conn
	stallBegin bool
	ctx        context.Context
}

func (c *stalledTarget) Connect(context.Context) (driver.Conn, error) { return c, nil }
func (c *stalledTarget) Driver() driver.Driver                        { return nil }
func (c *stalledTarget) Close() error                                 { return nil }
func (c *stalledTarget) Prepare(string) (driver.Stmt, error)          { return nil, errors.New("refused") }

func (c *stalledTarget) BeginTx(ctx context.Context, _ driver.TxOptions) (driver.Tx, error) {
	c.ctx = ctx
	if c.stallBegin {
		return nil, c.wait()
	}
	return c, nil
}

func (c *stalledTarget) Commit() error   { panic("a read-only transaction was committed") }
func (c *stalledTarget) Rollback() error { return c.wait() }

func (c *stalledTarget) wait() error {
	<-c.ctx.Done()
	return c.ctx.Err()
}

type readClassifier struct{}

func (readClassifier) Classify(context.Context, classifier.Request) (classifier.Result, error) {
	return classifier.Result{Kind: classifier.KindDQL}, nil
}

func TestReadOnlyEndsOnAStalledTarget(t *testing.T) {
	for name, tc := range map[string]struct {
		target stalledTarget
		want   time.Duration
	}{
		"while the transaction starts": {stalledTarget{stallBegin: true}, time.Second},
		"while it is rolled back":      {stalledTarget{}, rollbackTimeout},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				db := sql.OpenDB(&tc.target)
				defer func() { _ = db.Close() }()
				q := SQLReadOnly{Classifier: readClassifier{}, BeginTx: db.BeginTx, IsViolation: func(error) bool { return false }}
				ctx, cancel := context.WithTimeout(t.Context(), time.Second)
				defer cancel()
				start := time.Now()
				if _, err := q.StartQuery(ctx, cursor.QueryRequest{SQL: "SELECT 1"}); err == nil {
					t.Fatal("StartQuery() succeeded on a target that does not answer")
				}
				if took := time.Since(start); took != tc.want {
					t.Fatalf("StartQuery() returned after %s, want %s", took, tc.want)
				}
			})
		})
	}
}

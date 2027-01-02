package cockroachdb

import (
	"context"

	"github.com/sqlwarden/internal/engine/cursor"
	"github.com/sqlwarden/internal/engine/engines/postgres"
	"github.com/sqlwarden/internal/engine/result"
	"github.com/sqlwarden/internal/engine/transaction"
)

var _ transaction.NativeSession = (*driver)(nil)

// SupportsNativeSSH implements [transaction.NativeSSH].
func (*driver) SupportsNativeSSH(bool) bool { return true }

// PersistentNative implements [transaction.NativeSession].
func (*driver) PersistentNative() {}

// CheckNative implements [transaction.NativeSession].
func (*driver) CheckNative(ctx context.Context, sql string) error {
	return postgres.CheckNativeStatement(ctx, sql)
}

// PinNative implements [transaction.NativeSession].
func (d *driver) PinNative(ctx context.Context) error {
	return postgres.PinNativeSession(ctx, &d.Driver)
}

// ExecuteNative implements [transaction.NativeSession].
func (d *driver) ExecuteNative(ctx context.Context, sql string, opts cursor.ScanOptions) (*result.ResultSet, error) {
	return postgres.ExecuteNativeStatement(ctx, &d.Driver, sql, opts)
}

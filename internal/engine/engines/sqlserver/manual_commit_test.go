package sqlserver

import (
	"context"
	"errors"
	"net"
	"testing"

	"github.com/sqlwarden/internal/engine/classifier"
)

func TestManualCommitClassification(t *testing.T) {
	for _, tc := range []struct {
		sql  string
		kind classifier.Kind
	}{
		{"SELECT N'paid; shipped' AS status", classifier.KindDQL},
		{"SELECT COUNT(*) FROM dbo.edits", classifier.KindDQL},
		{"SELECT id FROM [dbo].[edits] WHERE id >= 1 ORDER BY id;", classifier.KindDQL},
		{"INSERT INTO dbo.edits (id) VALUES (1), (2)", classifier.KindDML},
		{"UPDATE dbo.edits SET id = id + 1 WHERE id = 2", classifier.KindDML},
		{"DELETE FROM dbo.edits WHERE id = 2", classifier.KindDML},
		{"SELECT id INTO edits_copy FROM edits", classifier.KindUnknown},
		{"SELECT id FROM edits WITH (UPDLOCK)", classifier.KindUnknown},
		{"SELECT dbo.custom_read()", classifier.KindUnknown},
		{"SELECT NEXT VALUE FOR edit_numbers", classifier.KindUnknown},
		{"INSERT INTO edits SELECT id FROM staging", classifier.KindUnknown},
		{"INSERT INTO edits EXEC dbo.fixture_procedure", classifier.KindUnknown},
		{"INSERT INTO edits OUTPUT inserted.id VALUES (1)", classifier.KindUnknown},
		{"SELECT id FROM other_database.dbo.edits", classifier.KindUnknown},
		{"CREATE TABLE managed_fixture (id int)", classifier.KindUnknown},
		{"ROLLBACK TRANSACTION", classifier.KindUnknown},
		{"SET IMPLICIT_TRANSACTIONS ON", classifier.KindUnknown},
		{"SELECT 1\nGO", classifier.KindUnknown},
		{"SELECT 1; SELECT 2", classifier.KindUnknown},
	} {
		t.Run(tc.sql, func(t *testing.T) {
			got, err := (&Driver{}).ClassifyManualCommit(t.Context(), tc.sql)
			if err != nil || got.Kind != tc.kind || tc.kind != classifier.KindUnknown && got.StatementCount != 1 {
				t.Fatalf("classify = %+v, %v; want %s", got, err, tc.kind)
			}
		})
	}
}

func TestManualCommitPinnedState(t *testing.T) {
	d := newConnectedDriver(t)
	if err := d.PinManualCommit(t.Context()); err != nil {
		t.Fatalf("manual connection preflight: %v", err)
	}
	if d.InTransaction() {
		t.Fatal("preflight left a transaction open")
	}
}

func TestManualCommitCancellationClosesTransport(t *testing.T) {
	client, server := net.Pipe()
	defer func() { _ = server.Close() }()
	wire := &manualTransport{sockets: []net.Conn{client}}
	d := &Driver{manual: wire}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	err := d.manualControl(ctx, func(context.Context) error {
		cancel()
		_, err := client.Read(make([]byte, 1))
		return err
	})
	if !errors.Is(err, errManualState) || !errors.Is(err, context.Canceled) {
		t.Fatalf("interrupted control did not discard its transport: %v", err)
	}
}

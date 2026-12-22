//go:build !engine_onboarding || enterprise

package query

import (
	"context"
	"errors"
	"testing"

	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/engine/classifier"
	"github.com/sqlwarden/internal/engine/safety"
)

const driverWithoutEngine = "driver-with-no-engine"

func TestMissingClassifierNeverReportsARead(t *testing.T) {
	c := EngineAnalyzers{}.Classifier(driverWithoutEngine)
	for _, sql := range []string{"SELECT 1", "WITH a AS (SELECT 1)\nDELETE\nFROM t", "DROP TABLE t", ""} {
		got, err := c.Classify(context.Background(), classifier.Request{SQL: sql})
		if err != nil {
			t.Fatalf("Classify(%q): %v", sql, err)
		}
		if got.Kind != classifier.KindUnknown {
			t.Errorf("Classify(%q) = %+v, want unknown", sql, got)
		}
	}
}

func TestMissingClassifierRequiresBroadExecute(t *testing.T) {
	for account, allowed := range map[int64]bool{userA: true, dqlUser: false, dmlUser: false, ddlUser: false} {
		h := newRuntimeHarness()
		h.svc.deps.Analyzers = EngineAnalyzers{}
		sid := h.addSession(account)
		_, err := h.svc.Execute(context.Background(), principal(account), executeInputFor(connRef(), ExecuteInput{SessionID: sid, SQL: "SELECT 1"}))
		ran := h.runtime.query != nil || h.runtime.execute != nil
		if allowed && (err != nil || !ran) {
			t.Errorf("account %d: err = %v, ran = %v, want the statement to run", account, err, ran)
		}
		if !allowed {
			if !errors.Is(err, ErrForbidden) || ran {
				t.Errorf("account %d: err = %v, ran = %v, want ErrForbidden without running", account, err, ran)
			}
			if len(h.denials.denials) != 1 || h.denials.denials[0].Permission != access.PermConnExecute {
				t.Errorf("account %d: denials = %+v, want one for %s", account, h.denials.denials, access.PermConnExecute)
			}
		}
	}
}

func TestMissingSafetyCheckerAlwaysAsksForConfirmation(t *testing.T) {
	sql := "DELETE FROM t WHERE id = 1"
	got, err := EngineAnalyzers{}.SafetyChecker(driverWithoutEngine).Check(context.Background(), safety.Request{SQL: sql})
	if err != nil {
		t.Fatalf("Check: %v", err)
	}
	if !got.Unsafe || len(got.Statements) != 1 || got.Statements[0].EndOffset != len(sql) {
		t.Fatalf("Check() = %+v, want the whole statement to need confirmation", got)
	}
}

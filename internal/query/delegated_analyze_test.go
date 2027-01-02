package query

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/engine"
	"github.com/sqlwarden/internal/execution"
)

type analyzeRuntime struct {
	*fakeRuntime
	opened  execution.OpenRequest
	queried int
	mode    string
}

func (r *analyzeRuntime) Open(ctx context.Context, req execution.OpenRequest) (execution.SessionInfo, error) {
	r.opened = req
	return r.fakeRuntime.Open(ctx, req)
}

func (r *analyzeRuntime) Query(ctx context.Context, _ execution.Scope, req execution.QueryRequest) (execution.QueryResult, error) {
	r.queried++
	if !req.Analyze || req.PlainPlan || req.UseCursor || req.Explain != nil {
		panic("not an actual plan request")
	}
	out := execution.QueryResult{ActualPlan: engine.ActualPlan{Plan: "private", Format: "tree"}, Exhausted: true}
	switch r.mode {
	case "late":
		<-ctx.Done()
	case "uncertain":
		return out, execution.ErrStopUnconfirmed
	case "ordinary":
		out.Result = &ResultSet{}
	case "partial":
		out.Exhausted = false
	case "large":
		out.ActualPlan.Plan = string(make([]byte, 500))
	}
	return out, nil
}

func TestAnalyzeLifecycle(t *testing.T) {
	for _, mode := range []string{"driver", "changed", "narrow", "late", "uncertain", "ordinary", "partial", "large"} {
		t.Run(mode, func(t *testing.T) {
			delegatedTest(t, func(t *testing.T, h *delegatedHarness) {
				fake, p := changeHarness(h)
				p.Subject.ID = userA
				g := h.grants["g"]
				g.AccountID = userA
				g.Operations = []string{access.PermConnExecute}
				h.grants["g"] = g
				r := &analyzeRuntime{fakeRuntime: fake.fakeRuntime, mode: mode}
				h.svc.deps.Runtime = r
				r.onOpen = func(info *execution.SessionInfo) error {
					info.Driver = "postgres"
					switch mode {
					case "driver":
						info.Driver = "mysql"
					case "changed":
						info.Driver = "mysql"
						h.target.engine = "mysql"
					case "narrow":
						g.Operations = []string{access.PermConnDQL}
						h.grants["g"] = g
					}
					return nil
				}
				start := time.Now()
				out, err := h.svc.AnalyzeDelegated(t.Context(), p, AnalyzeInput{ConnectionID: testConn, SQL: "SELECT 1", ConfirmExecute: true})
				if err == nil || out.Plan != "" || !r.opened.ReadOnly || !r.opened.Analyze || !r.opened.Ephemeral || r.opened.AgentEnded != nil || len(r.closed) != 1 {
					t.Fatalf("unexpected result %v, closed %v", err, r.closed)
				}
				want := 1
				switch mode {
				case "driver", "changed", "narrow":
					want = 0
				case "late":
					if !errors.Is(err, context.DeadlineExceeded) || time.Since(start) != time.Minute {
						t.Fatal(err)
					}
				case "uncertain":
					if !errors.Is(err, ErrStopUnconfirmed) {
						t.Fatal(err)
					}
				case "large":
					if !errors.Is(err, ErrRowTooLarge) {
						t.Fatal(err)
					}
				}
				if r.queried != want {
					t.Fatalf("queried %d times", r.queried)
				}
			})
		})
	}
}

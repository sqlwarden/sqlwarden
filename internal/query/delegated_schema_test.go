package query

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"reflect"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/audit"
	"github.com/sqlwarden/internal/engine/metadata"
	"github.com/sqlwarden/internal/execution"
)

// schemaLookupTest runs test with grants that allow conn:read only.
func schemaLookupTest(t *testing.T, test func(t *testing.T, h *delegatedHarness)) {
	t.Helper()
	delegatedTest(t, func(t *testing.T, h *delegatedHarness) {
		for id, grant := range h.grants {
			grant.Operations = []string{access.PermConnRead}
			h.grants[id] = grant
		}
		test(t, h)
	})
}

// listDatabases asks for the root folder of the test connection.
func (h *delegatedHarness) listDatabases(ctx context.Context, p access.Principal, id execution.SessionID) error {
	listing, err := h.svc.SchemaNode(ctx, p, SchemaNodeInput{Ref: connRef(), ID: id, Folder: "databases"})
	if err == nil && (len(listing.Items) != 1 || listing.Items[0].Name != "main") {
		return fmt.Errorf("listing = %+v", listing)
	}
	return err
}

func (h *delegatedHarness) startLookup(ctx context.Context, p access.Principal, id execution.SessionID) <-chan error {
	done := make(chan error, 1)
	go func() { done <- h.listDatabases(ctx, p, id) }()
	synctest.Wait()
	return done
}

func blockLookup(ctx context.Context, _ int) error { return untilDone(ctx) }

func TestSchemaLookupConnectsOnceForTheSameRequest(t *testing.T) {
	schemaLookupTest(t, func(t *testing.T, h *delegatedHarness) {
		h.policy.policy.AgentMaxActionsPerMinute = 1
		p := delegatedPrincipal("g", "c")
		for range 3 {
			if err := h.listDatabases(t.Context(), p, "browser"); err != nil {
				t.Fatal(err)
			}
		}
		if h.target.connects != 1 || h.target.closes != 1 || h.target.lookups != 1 {
			t.Errorf("connects = %d, closes = %d, lookups = %d, want one each", h.target.connects, h.target.closes, h.target.lookups)
		}
		if err := h.listDatabases(t.Context(), principal(dqlUser), ""); err != nil {
			t.Errorf("the account does not get the cached folder: %v", err)
		}
		if _, err := h.svc.RunDelegatedRead(t.Context(), p, delegatedRead("1")); !errors.Is(err, ErrForbidden) || h.target.queries != 0 {
			t.Errorf("read with conn:read only = %v after %d queries", err, h.target.queries)
		}
	})
}

type countedSchemaRuntime struct {
	Runtime
	opens int
}

func (r *countedSchemaRuntime) Open(ctx context.Context, req execution.OpenRequest) (execution.SessionInfo, error) {
	r.opens++
	return r.Runtime.Open(ctx, req)
}

func requireSchemaRate(t *testing.T, err error, live bool, retry time.Duration) {
	t.Helper()
	var rate *AgentSchemaRateError
	if !errors.As(err, &rate) || rate.Live != live || rate.RetryAfter != retry {
		t.Fatalf("got %v, want schema limit (live=%t) for %v", err, live, retry)
	}
}

func TestSchemaRequestRate(t *testing.T) {
	schemaLookupTest(t, func(t *testing.T, h *delegatedHarness) {
		ctx, p := t.Context(), delegatedPrincipal("g", "first")
		r := &countedSchemaRuntime{Runtime: h.runtime}
		h.svc.deps.Runtime = r
		var events []audit.Event
		writer := audit.WriterFunc(func(_ context.Context, e audit.Event) error { events = append(events, e); return nil })
		h.svc.deps.Audit = writer
		h.svc.deps.Requirer = access.NewRequirer(blockingDirectory{}, fakePolicy{}, access.WithGrants(h.grants), access.WithDenialRecorder(audit.NewDenialRecorder(writer, nil)))
		if err := h.listDatabases(ctx, p, ""); err != nil {
			t.Fatal(err)
		}
		grant := h.grants["g"]
		denied := grant
		denied.Operations = nil
		h.grants["g"] = denied
		for range 119 {
			if err := h.listDatabases(ctx, p, ""); !errors.Is(err, ErrForbidden) {
				t.Fatal(err)
			}
		}
		p.Credential.ID = "second"
		_, err := h.svc.SchemaTree(ctx, p, connRef())
		requireSchemaRate(t, err, false, time.Minute)
		h.grants["g"] = grant
		requireSchemaRate(t, h.listDatabases(ctx, p, ""), false, time.Minute)
		_, err = h.svc.SchemaObjects(ctx, p, SchemaObjectsInput{Ref: connRef()})
		requireSchemaRate(t, err, false, time.Minute)
		_, err = h.svc.ObjectDefinition(ctx, p, ObjectDefinitionInput{Ref: connRef()})
		requireSchemaRate(t, err, false, time.Minute)
		_, err = h.svc.SchemaRelationships(ctx, p, SchemaRelationshipsInput{Ref: connRef()})
		requireSchemaRate(t, err, false, time.Minute)
		if len(events) != 120 || events[0].Action != "agent.action" || events[119].Action != audit.ActionAccessDenied || r.opens != 1 {
			t.Fatalf("events=%d opens=%d, want one load and 119 denials", len(events), r.opens)
		}
		for _, other := range []access.Principal{principal(dqlUser), delegatedPrincipal("h", "second")} {
			if err := h.listDatabases(ctx, other, ""); err != nil {
				t.Fatal(err)
			}
		}
		<-time.After(time.Minute)
		if err := h.listDatabases(ctx, p, ""); err != nil {
			t.Fatal(err)
		}
	})
}

func TestSchemaLiveRate(t *testing.T) {
	delegatedTest(t, func(t *testing.T, h *delegatedHarness) {
		ctx, p := t.Context(), delegatedPrincipal("g", "first")
		h.policy.policy.AgentMaxActionsPerMinute = 1
		r := &countedSchemaRuntime{Runtime: h.runtime}
		h.svc.deps.Runtime = r
		if err := h.listDatabases(ctx, p, ""); err != nil {
			t.Fatal(err)
		}
		fail := errors.New("connect failed")
		h.target.onConnect = func(context.Context) error { return fail }
		for range 29 {
			if _, err := h.svc.ObjectDefinition(ctx, p, ObjectDefinitionInput{Ref: connRef()}); !errors.Is(err, fail) {
				t.Fatalf("connect: %v", err)
			}
		}
		h.target.onConnect = nil
		p.Credential.ID = "second"
		<-time.After(time.Minute - time.Millisecond)
		_, err := h.svc.SchemaObjects(ctx, p, SchemaObjectsInput{Ref: connRef(), Refs: []metadata.ObjectRef{triggerRef}})
		requireSchemaRate(t, err, true, time.Millisecond)
		_, err = h.svc.SchemaRelationships(ctx, p, SchemaRelationshipsInput{Ref: connRef()})
		requireSchemaRate(t, err, true, time.Millisecond)
		if r.opens != 30 {
			t.Fatalf("opens=%d, want 30", r.opens)
		}
		if _, err := h.svc.RunDelegatedRead(ctx, p, delegatedRead("read")); err != nil {
			t.Fatal(err)
		}
		if err := h.listDatabases(ctx, p, ""); err != nil {
			t.Fatal(err)
		}
		<-time.After(time.Millisecond)
		if _, err := h.svc.SchemaObjects(ctx, p, SchemaObjectsInput{Ref: connRef(), Refs: []metadata.ObjectRef{triggerRef}}); err != nil {
			t.Fatal(err)
		}
	})
}

func TestSchemaLiveRateLastPlace(t *testing.T) {
	schemaLookupTest(t, func(t *testing.T, h *delegatedHarness) {
		h.svc.deps.SchemaLiveLoadsPerMinute = 1
		p := delegatedPrincipal("g", "c")
		h.target.onConnect = untilDone
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		h.svc.deps.Settings = agentActionRatePolicy{h.policy.policy}
		done := make(chan error, 2)
		for range 2 {
			go func() { done <- h.listDatabases(ctx, p, "") }()
		}
		synctest.Wait()
		requireSchemaRate(t, <-done, true, time.Minute)
		cancel()
		requireEnded(t, "admitted lookup", done, context.Canceled)
		h.target.onConnect = nil
		if err := h.listDatabases(t.Context(), delegatedPrincipal("h", "c"), ""); err != nil {
			t.Fatal(err)
		}
	})
}

func TestSchemaLookupIncludesSources(t *testing.T) {
	schemaLookupTest(t, func(t *testing.T, h *delegatedHarness) {
		read := func(p access.Principal) []metadata.Descriptor {
			t.Helper()
			objects, err := h.svc.SchemaObjects(t.Context(), p, SchemaObjectsInput{Ref: connRef(), Refs: []metadata.ObjectRef{triggerRef}})
			if err != nil || len(objects) != 1 {
				t.Fatalf("objects = %+v, %v", objects, err)
			}
			return objects[0].Descriptors
		}
		for _, state := range []string{"loaded", "cached"} {
			if got := read(delegatedPrincipal("g", "c")); len(got) != 2 || got[0].Source == nil || got[0].Source.Body != "source-marker" || got[1].Kind != "fields" {
				t.Errorf("%s descriptors of the agent = %+v, want source and fields", state, got)
			}
			if got := read(principal(dqlUser)); len(got) != 2 || got[0].Source == nil || got[0].Source.Body != "source-marker" {
				t.Errorf("descriptors of the account after the %s ones = %+v, want the source kept", state, got)
			}
		}
		if h.target.connects != 1 {
			t.Errorf("connects = %d, want 1", h.target.connects)
		}
	})
}

func TestRefusedSchemaLookupDoesNotOpenTheTarget(t *testing.T) {
	for name, tc := range map[string]struct {
		change func(h *delegatedHarness, g *access.Grant)
		refs   int
		want   error
	}{
		"no permissions":     {func(_ *delegatedHarness, g *access.Grant) { g.Operations = nil }, 1, ErrForbidden},
		"another connection": {func(_ *delegatedHarness, g *access.Grant) { g.ConnectionIDs = []int64{testConn + 1} }, 1, ErrForbidden},
		"revoked grant":      {func(_ *delegatedHarness, g *access.Grant) { now := time.Now(); g.RevokedAt = &now }, 1, ErrForbidden},
		"expired grant":      {func(_ *delegatedHarness, g *access.Grant) { g.ExpiresAt = time.Now() }, 1, ErrForbidden},
		"no time limit": {func(h *delegatedHarness, g *access.Grant) {
			h.policy.policy.AgentMaxDuration, g.MaxDuration = 0, time.Second
		}, 1, ErrForbidden},
		"no session limit":     {func(h *delegatedHarness, _ *access.Grant) { h.policy.policy.AgentLimits.PerGrant = 0 }, 1, execution.ErrAgentSessionLimit},
		"more than 20 objects": {func(*delegatedHarness, *access.Grant) {}, 21, ErrValidation},
	} {
		t.Run(name, func(t *testing.T) {
			schemaLookupTest(t, func(t *testing.T, h *delegatedHarness) {
				grant := h.grants["g"]
				tc.change(h, &grant)
				h.grants["g"] = grant
				p := delegatedPrincipal("g", "c")
				_, err := h.svc.SchemaObjects(t.Context(), p, SchemaObjectsInput{Ref: connRef(), Refs: make([]metadata.ObjectRef, tc.refs)})
				if !errors.Is(err, tc.want) {
					t.Errorf("objects = %v, want %v", err, tc.want)
				}
				if tc.refs == 1 {
					if d, err := h.svc.ObjectDefinition(t.Context(), p, ObjectDefinitionInput{Ref: connRef(), Object: triggerRef}); d != nil || !errors.Is(err, tc.want) {
						t.Errorf("definition = %v, %v, want nil, %v", d, err, tc.want)
					}
					if g, err := h.svc.SchemaRelationships(t.Context(), p, SchemaRelationshipsInput{Ref: connRef(), Path: mainScope}); g != nil || !errors.Is(err, tc.want) {
						t.Errorf("relationships = %v, %v, want nil, %v", g, err, tc.want)
					}
					if err := h.listDatabases(t.Context(), p, ""); !errors.Is(err, tc.want) {
						t.Errorf("folder = %v, want %v", err, tc.want)
					}
				}
				if h.target.connects != 0 {
					t.Errorf("connects = %d, want none", h.target.connects)
				}
			})
		})
	}
}

func TestOtherDelegatedSchemaCallsDoNotOpenTheTarget(t *testing.T) {
	schemaLookupTest(t, func(t *testing.T, h *delegatedHarness) {
		p := delegatedPrincipal("g", "c")
		_, refresh := h.svc.RefreshSchema(t.Context(), p, RefreshSchemaInput{Ref: connRef()})
		if !errors.Is(refresh, ErrSchemaSessionRequired) {
			t.Errorf("refresh = %v, want ErrSchemaSessionRequired", refresh)
		}
		if h.target.connects != 0 {
			t.Errorf("connects = %d, want none", h.target.connects)
		}
	})
}

func TestUnsupportedSchemaLookups(t *testing.T) {
	schemaLookupTest(t, func(t *testing.T, h *delegatedHarness) {
		p := delegatedPrincipal("g", "c")
		_, definition := h.svc.ObjectDefinition(t.Context(), p, ObjectDefinitionInput{Ref: connRef(), Object: triggerRef})
		_, relationships := h.svc.SchemaRelationships(t.Context(), p, SchemaRelationshipsInput{Ref: connRef(), Path: mainScope})
		if !errors.Is(definition, execution.ErrDefinitionUnsupported) || !errors.Is(relationships, execution.ErrRelationshipsUnsupported) {
			t.Errorf("definition = %v, relationships = %v, want unsupported", definition, relationships)
		}
		if h.target.connects != 2 || h.target.closes != 2 {
			t.Errorf("connects = %d, closes = %d, want two each", h.target.connects, h.target.closes)
		}
	})
}

func TestSchemaLookupEndsAtTheEarliestBound(t *testing.T) {
	const second = time.Second
	for name, tc := range map[string]struct{ server, credential, grantExpiry, maxDuration, request, connect, want time.Duration }{
		"server":             {5 * second, time.Hour, time.Hour, 0, time.Hour, 0, 5 * second},
		"grant duration":     {30 * second, time.Hour, time.Hour, 4 * second, time.Hour, 0, 4 * second},
		"grant expiry":       {30 * second, time.Hour, 3 * second, 0, time.Hour, 0, 3 * second},
		"request":            {30 * second, time.Hour, time.Hour, 0, 2 * second, 0, 2 * second},
		"includes connect":   {8 * second, time.Hour, time.Hour, 0, time.Hour, 6 * second, 8 * second},
		"while connecting":   {5 * second, time.Hour, time.Hour, 0, time.Hour, 6 * second, 5 * second},
		"not the token's":    {8 * second, second, time.Hour, 0, time.Hour, 0, 8 * second},
		"token of a connect": {8 * second, second, time.Hour, 0, time.Hour, 3 * second, 8 * second},
	} {
		t.Run(name, func(t *testing.T) {
			schemaLookupTest(t, func(t *testing.T, h *delegatedHarness) {
				h.target.onLookup = blockLookup
				h.target.onConnect = func(ctx context.Context) error {
					select {
					case <-time.After(tc.connect):
						return nil
					case <-ctx.Done():
						return ctx.Err()
					}
				}
				grant := h.grants["g"]
				grant.ExpiresAt, grant.MaxDuration = time.Now().Add(tc.grantExpiry), tc.maxDuration
				h.grants["g"] = grant
				h.policy.policy.AgentMaxDuration = tc.server
				p := delegatedPrincipal("g", "c")
				p.Credential.ExpiresAt = time.Now().Add(tc.credential)
				ctx, cancel := context.WithTimeout(t.Context(), tc.request)
				defer cancel()
				start := time.Now()
				if err := h.listDatabases(ctx, p, ""); !errors.Is(err, context.DeadlineExceeded) || time.Since(start) != tc.want {
					t.Fatalf("lookup ended with %v after %v, want the deadline after %v", err, time.Since(start), tc.want)
				}
			})
		})
	}
}

func TestRevokedSchemaLookup(t *testing.T) {
	for name, tc := range map[string]struct {
		engine  string
		confirm bool
	}{
		"confirmed":               {"blocking", true},
		"unconfirmed":             {"blocking", false},
		"driver without a cancel": {"uncancelable", false},
	} {
		t.Run(name, func(t *testing.T) {
			schemaLookupTest(t, func(t *testing.T, h *delegatedHarness) {
				h.target.engine, h.target.unconfirmed = tc.engine, !tc.confirm
				h.policy.policy.AgentLimits.PerGrant = 1
				release := make(chan struct{})
				h.target.onLookup = blockLookup
				if tc.engine == "uncancelable" {
					h.target.onLookup = func(context.Context, int) error { <-release; return nil }
				}
				p := delegatedPrincipal("g", "c")
				lookup := h.startLookup(t.Context(), p, "")
				requireRunning(t, "lookup", lookup)

				revoking, giveUp := context.WithTimeout(t.Context(), time.Second)
				defer giveUp()
				_, err := h.runtime.RevokeGrant(revoking, "g")
				out := <-lookup
				if !errors.Is(out, context.Canceled) || errors.Is(out, execution.ErrStopUnconfirmed) == tc.confirm {
					t.Errorf("lookup = %v, want a stop with confirmed = %t", out, tc.confirm)
				}
				if tc.engine != "uncancelable" {
					if err != nil {
						t.Errorf("RevokeGrant = %v", err)
					}
					return
				}
				if !errors.Is(err, execution.ErrStillClosing) || h.target.closes != 0 {
					t.Errorf("RevokeGrant = %v after %d closes, want the session to wait for its catalog query", err, h.target.closes)
				}
				if err := h.listDatabases(t.Context(), p, ""); !errors.Is(err, execution.ErrAgentSessionLimit) {
					t.Errorf("lookup while the target still works = %v, want the slot taken", err)
				}
				close(release)
			})
		})
	}
}

// Some targets answer an interrupted query with a part of its rows and no error.
func TestInterruptedSchemaLookupIsNotCached(t *testing.T) {
	schemaLookupTest(t, func(t *testing.T, h *delegatedHarness) {
		h.target.onLookup = func(ctx context.Context, _ int) error { <-ctx.Done(); return nil }
		lookup := h.startLookup(t.Context(), delegatedPrincipal("g", "c"), "")
		if _, err := h.runtime.RevokeGrant(t.Context(), "g"); err != nil {
			t.Fatal(err)
		}
		requireEnded(t, "lookup", lookup, context.Canceled)
		if err := h.listDatabases(t.Context(), principal(dqlUser), ""); !errors.Is(err, ErrSchemaSessionRequired) {
			t.Errorf("folder after an interrupted lookup = %v, want nothing cached", err)
		}
	})
}

func TestSchemaLookupChecksTheGrantAgainAfterTheConnect(t *testing.T) {
	schemaLookupTest(t, func(t *testing.T, h *delegatedHarness) {
		var events []audit.Event
		writer := audit.WriterFunc(func(_ context.Context, e audit.Event) error { events = append(events, e); return nil })
		h.svc.deps.Audit = writer
		h.svc.deps.Requirer = access.NewRequirer(blockingDirectory{}, fakePolicy{}, access.WithGrants(h.grants), access.WithDenialRecorder(audit.NewDenialRecorder(writer, nil)))
		h.target.onConnect = func(context.Context) error { delete(h.grants, "g"); return nil }
		err := h.listDatabases(t.Context(), delegatedPrincipal("g", "c"), "")
		if !errors.Is(err, ErrForbidden) || h.target.connects != 1 || h.target.lookups != 0 {
			t.Errorf("lookup = %v after %d connects and %d lookups", err, h.target.connects, h.target.lookups)
		}
		if len(events) != 1 || events[0].Action != audit.ActionAccessDenied {
			t.Errorf("events = %+v, want one access.denied", events)
		}
	})
}

func TestSchemaLookupAudit(t *testing.T) {
	broken := errors.New("target-marker")
	for name, tc := range map[string]struct {
		connect, load error
		reason        string
		events        int
	}{
		"success":        {nil, nil, "", 1},
		"failed load":    {nil, broken, "failed", 1},
		"failed connect": {broken, nil, "", 0},
	} {
		t.Run(name, func(t *testing.T) {
			schemaLookupTest(t, func(t *testing.T, h *delegatedHarness) {
				h.svc.deps.Logger = slog.New(slog.NewTextHandler(h.logs, nil))
				var events []audit.Event
				h.svc.deps.Audit = audit.WriterFunc(func(_ context.Context, e audit.Event) error {
					if h.target.closes != 1 {
						t.Errorf("closes = %d before the event, want 1", h.target.closes)
					}
					events = append(events, e)
					return nil
				})
				h.target.onConnect = func(context.Context) error { return tc.connect }
				h.target.onLookup = func(context.Context, int) error { return tc.load }
				p := delegatedPrincipal("g", "c")
				refs := []metadata.ObjectRef{triggerRef, {Scope: mainScope, Kind: "table", Name: "name-marker"}}
				for range 2 {
					_, err := h.svc.SchemaObjects(t.Context(), p, SchemaObjectsInput{Ref: connRef(), Refs: refs})
					if want := errors.Join(tc.connect, tc.load); (err == nil) != (want == nil) {
						t.Fatalf("lookup = %v", err)
					}
					if err != nil {
						break
					}
				}
				if len(events) != tc.events {
					t.Fatalf("events = %+v, want %d", events, tc.events)
				}
				if strings.Contains(fmt.Sprint(events, h.logs), "-marker") || !strings.Contains(h.logs.String(), "grant_id=g") {
					t.Errorf("events = %+v, logs = %s", events, h.logs)
				}
				if tc.events == 0 {
					return
				}
				outcome, rows := audit.OutcomeSuccess, "2"
				if tc.load != nil {
					outcome, rows = audit.OutcomeFailure, "0"
				}
				want := map[string]string{
					"operation": "schema:read", "grant_id": "g", "workspace_id": "10", "driver": "blocking",
					"duration_ms": "0", "rows": rows, "truncated": "false",
				}
				if e := events[0]; e.Action != "agent.action" || e.ResourceID != "30" || e.Outcome != outcome || e.DecisionReason != tc.reason || !reflect.DeepEqual(e.Metadata, want) {
					t.Errorf("event = %+v", e)
				}
			})
		})
	}
}

func TestSchemaLookupAndEditorLoadTheSameFolderApart(t *testing.T) {
	for _, first := range []string{"agent", "editor"} {
		t.Run(first+" first", func(t *testing.T) {
			schemaLookupTest(t, func(t *testing.T, h *delegatedHarness) {
				release := make(chan struct{})
				h.target.onLookup = func(ctx context.Context, n int) error {
					if (n == 1) == (first == "agent") {
						return untilDone(ctx)
					}
					<-release
					return nil
				}
				session := h.openEditor(t)
				var agent, editor <-chan error
				startAgent := func() { agent = h.startLookup(t.Context(), delegatedPrincipal("g", "c"), "") }
				if first == "agent" {
					startAgent()
				}
				editor = h.startLookup(t.Context(), principal(dqlUser), session.ID)
				if first == "editor" {
					startAgent()
				}
				requireRunning(t, "agent", agent)
				requireRunning(t, "editor", editor)
				if _, err := h.runtime.RevokeGrant(t.Context(), "g"); err != nil {
					t.Fatal(err)
				}
				requireEnded(t, "agent", agent, context.Canceled)
				requireRunning(t, "editor after the revocation", editor)
				close(release)
				requireEnded(t, "editor", editor, nil)
				h.closeEditor(t, session)
			})
		})
	}
}

func TestSchemaLookupDoesNotWaitForTheEditor(t *testing.T) {
	schemaLookupTest(t, func(t *testing.T, h *delegatedHarness) {
		release := make(chan struct{})
		h.target.onLookup = func(_ context.Context, n int) error {
			if n == 1 {
				<-release
			}
			return nil
		}
		session := h.openEditor(t)
		editor := h.startLookup(t.Context(), principal(dqlUser), session.ID)
		if err := h.listDatabases(t.Context(), delegatedPrincipal("g", "c"), ""); err != nil {
			t.Errorf("agent = %v, want its own result", err)
		}
		requireRunning(t, "editor", editor)
		close(release)
		requireEnded(t, "editor", editor, nil)
		h.closeEditor(t, session)
	})
}

// Closing the account's session does not wait for its catalog query.
func TestEditorLoadIsNotAStatementOfItsSession(t *testing.T) {
	schemaLookupTest(t, func(t *testing.T, h *delegatedHarness) {
		release := make(chan struct{})
		h.target.onLookup = func(context.Context, int) error { <-release; return nil }
		session := h.openEditor(t)
		editor := h.startLookup(t.Context(), principal(dqlUser), session.ID)
		if err := h.runtime.Cancel(t.Context(), session.Scope, session.ID); err != nil {
			t.Fatal(err)
		}
		if _, err := h.runtime.Query(t.Context(), session.Scope, execution.QueryRequest{SessionID: session.ID, SQL: "SELECT 1", UseCursor: true}); err != nil {
			t.Errorf("a query beside the load = %v", err)
		}
		if err := h.runtime.Close(t.Context(), session.Scope, session.ID); err != nil || h.target.closes != 1 {
			t.Errorf("disconnect = %v after %d closes", err, h.target.closes)
		}
		requireRunning(t, "editor", editor)
		close(release)
		requireEnded(t, "editor", editor, nil)
	})
}

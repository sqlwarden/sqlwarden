package access

import (
	"context"
	"errors"
	"slices"
	"testing"
)

type recordedDenials struct {
	denials []Denial
}

func (r *recordedDenials) RecordDenial(_ context.Context, d Denial) {
	r.denials = append(r.denials, d)
}

func (r *recordedDenials) only(t *testing.T) Denial {
	t.Helper()
	if len(r.denials) != 1 {
		t.Fatalf("recorded %d denials, want 1: %+v", len(r.denials), r.denials)
	}
	return r.denials[0]
}

type listPolicy struct {
	fakePolicy
	effective []string
}

func (p listPolicy) EffectivePermissions(context.Context, int64, int64, string, string, int64) ([]string, error) {
	return slices.Clone(p.effective), nil
}

func (listPolicy) Prefetch(context.Context, int64, int64, string, string, []int64) error {
	return nil
}

func newRecordingRequirer() (*Requirer, *recordedDenials, fakePolicy) {
	dir, policy := newRequireFixture()
	policy.grants[grantKey(reqAccount, reqOrg, "org", "org", reqOrg, PermOrgWrite)] = true
	rec := &recordedDenials{}
	return NewRequirer(dir, policy, WithDenialRecorder(rec)), rec, policy
}

func boundTo(orgID int64) *int64 { return &orgID }

func TestRequirerRecordsMembershipDenialsAsNotFound(t *testing.T) {
	tests := []struct {
		name      string
		principal Principal
		reason    string
	}{
		{"non-account subject", Principal{Subject: SubjectRef{Kind: SubjectServiceAccount, ID: reqAccount}}, DenyReasonSubjectKind},
		{"org binding mismatch", Principal{Subject: SubjectRef{Kind: SubjectAccount, ID: reqAccount}, OrgBinding: boundTo(2)}, DenyReasonOrgBinding},
		{"non-member", accountPrincipal(99), DenyReasonNotOrgMember},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req, rec, _ := newRecordingRequirer()
			if _, err := req.Org(context.Background(), tt.principal, reqOrg); !errors.Is(err, ErrNotFound) {
				t.Fatalf("Org error = %v, want ErrNotFound", err)
			}
			got := rec.only(t)
			if got.Reason != tt.reason || got.OrgID != reqOrg || got.ResourceType != "org" || got.ResourceID != reqOrg || got.Permission != "" {
				t.Fatalf("denial = %+v, want reason %s on org %d", got, tt.reason, reqOrg)
			}
		})
	}
}

func TestRequirerOrgPermission(t *testing.T) {
	ctx := context.Background()
	req, rec, _ := newRecordingRequirer()

	org, err := req.OrgPermission(ctx, accountPrincipal(reqAccount), reqOrg, PermOrgWrite)
	if err != nil || org.ID != reqOrg {
		t.Fatalf("OrgPermission = %+v, %v; want org %d", org, err, reqOrg)
	}
	if _, err := req.OrgPermission(ctx, accountPrincipal(reqAccount), reqOrg, ""); err != nil {
		t.Fatalf("membership-only OrgPermission error = %v", err)
	}
	if len(rec.denials) != 0 {
		t.Fatalf("allowed calls recorded denials: %+v", rec.denials)
	}

	if _, err := req.OrgPermission(ctx, accountPrincipal(reqAccount), reqOrg, PermOrgDelete); !errors.Is(err, ErrForbidden) {
		t.Fatalf("missing permission error = %v, want ErrForbidden", err)
	}
	got := rec.only(t)
	if got.Reason != DenyReasonMissingPermission || got.Permission != PermOrgDelete || got.ResourceType != "org" {
		t.Fatalf("denial = %+v, want missing %s on org", got, PermOrgDelete)
	}
}

func TestRequirerCeilingNarrowsGrants(t *testing.T) {
	ctx := context.Background()
	ref := ConnRef{OrgID: reqOrg, WorkspaceID: reqWorkspace, ConnectionID: reqConn}

	t.Run("nil ceiling imposes no limit", func(t *testing.T) {
		req, _, _ := newRecordingRequirer()
		if _, _, err := req.Connection(ctx, accountPrincipal(reqAccount), ref, PermConnUpdate); err != nil {
			t.Fatalf("Connection error = %v", err)
		}
	})

	t.Run("ceiling without the permission denies a granted permission", func(t *testing.T) {
		req, rec, _ := newRecordingRequirer()
		p := accountPrincipal(reqAccount)
		p.Ceiling = &ScopeSet{Permissions: []string{PermConnRead}}
		if _, _, err := req.Connection(ctx, p, ref, PermConnUpdate); !errors.Is(err, ErrForbidden) {
			t.Fatalf("Connection error = %v, want ErrForbidden", err)
		}
		if got := rec.only(t); got.Reason != DenyReasonCeiling || got.Permission != PermConnUpdate {
			t.Fatalf("denial = %+v, want ceiling on %s", got, PermConnUpdate)
		}
		if _, _, err := req.Connection(ctx, p, ref, PermConnRead); err != nil {
			t.Fatalf("permission inside the ceiling error = %v", err)
		}
	})

	t.Run("empty ceiling admits nothing", func(t *testing.T) {
		req, _, _ := newRecordingRequirer()
		p := accountPrincipal(reqAccount)
		p.Ceiling = &ScopeSet{}
		if req.Can(ctx, p, reqOrg, "org", "workspace", reqWorkspace, PermWsRead) {
			t.Fatal("Can = true under an empty ceiling")
		}
	})

	t.Run("ceiling never grants beyond RBAC", func(t *testing.T) {
		req, rec, _ := newRecordingRequirer()
		p := accountPrincipal(reqAccount)
		p.Ceiling = &ScopeSet{Permissions: []string{PermConnDelete}}
		if _, _, err := req.Connection(ctx, p, ref, PermConnDelete); !errors.Is(err, ErrForbidden) {
			t.Fatalf("Connection error = %v, want ErrForbidden", err)
		}
		if got := rec.only(t); got.Reason != DenyReasonMissingPermission {
			t.Fatalf("denial reason = %q, want %q", got.Reason, DenyReasonMissingPermission)
		}
	})
}

func TestRequirerOrgBindingDeniesOtherOrgs(t *testing.T) {
	ctx := context.Background()
	req, rec, _ := newRecordingRequirer()
	bound := accountPrincipal(reqAccount)
	bound.OrgBinding = boundTo(reqOrg)
	if _, err := req.Workspace(ctx, bound, reqOrg, reqWorkspace, PermWsRead); err != nil {
		t.Fatalf("bound to the routed org: Workspace error = %v", err)
	}

	bound.OrgBinding = boundTo(2)
	if req.Can(ctx, bound, reqOrg, "org", "workspace", reqWorkspace, PermWsRead) {
		t.Fatal("Can = true for a principal bound to another org")
	}
	if err := req.Authorize(ctx, bound, reqOrg, "org", "workspace", reqWorkspace, PermWsRead); !errors.Is(err, ErrForbidden) {
		t.Fatalf("Authorize error = %v, want ErrForbidden", err)
	}
	if got := rec.only(t); got.Reason != DenyReasonOrgBinding {
		t.Fatalf("denial reason = %q, want %q", got.Reason, DenyReasonOrgBinding)
	}
}

func TestRequirerCanRecordsNothingAndAuthorizeRecords(t *testing.T) {
	ctx := context.Background()
	req, rec, _ := newRecordingRequirer()
	p := accountPrincipal(reqAccount)

	if req.Can(ctx, p, reqOrg, "org", "workspace", reqWorkspace, PermWsWrite) {
		t.Fatal("Can = true without a grant")
	}
	if len(rec.denials) != 0 {
		t.Fatalf("Can recorded denials: %+v", rec.denials)
	}
	if err := req.Authorize(ctx, p, reqOrg, "org", "workspace", reqWorkspace, PermWsRead); err != nil {
		t.Fatalf("granted Authorize error = %v", err)
	}
	if err := req.Authorize(ctx, p, reqOrg, "org", "workspace", reqWorkspace, PermWsWrite); !errors.Is(err, ErrForbidden) {
		t.Fatalf("Authorize error = %v, want ErrForbidden", err)
	}
	got := rec.only(t)
	if got.Reason != DenyReasonMissingPermission || got.ResourceType != "workspace" || got.ResourceID != reqWorkspace || got.Permission != PermWsWrite {
		t.Fatalf("denial = %+v", got)
	}
}

func TestRequirerRecordsWorkspaceMembershipDenial(t *testing.T) {
	req, rec, _ := newRecordingRequirer()
	if _, err := req.WorkspaceMember(context.Background(), accountPrincipal(reqAccount), reqOrg, 11); !errors.Is(err, ErrForbidden) {
		t.Fatalf("WorkspaceMember error = %v, want ErrForbidden", err)
	}
	if got := rec.only(t); got.Reason != DenyReasonNotWorkspaceMember || got.ResourceType != "workspace" || got.ResourceID != 11 {
		t.Fatalf("denial = %+v", got)
	}
}

func TestRequirerConnectionAnyOfDenial(t *testing.T) {
	ctx := context.Background()
	ref := ConnRef{OrgID: reqOrg, WorkspaceID: reqWorkspace, ConnectionID: reqConn}

	t.Run("any granted permission suffices", func(t *testing.T) {
		req, rec, _ := newRecordingRequirer()
		if _, _, err := req.Connection(ctx, accountPrincipal(reqAccount), ref, PermConnDelete, PermConnRead); err != nil {
			t.Fatalf("Connection error = %v", err)
		}
		if len(rec.denials) != 0 {
			t.Fatalf("allowed call recorded denials: %+v", rec.denials)
		}
	})

	t.Run("denial names every permission tried", func(t *testing.T) {
		req, rec, _ := newRecordingRequirer()
		if _, _, err := req.Connection(ctx, accountPrincipal(reqAccount), ref, PermConnDelete, PermConnCreate); !errors.Is(err, ErrForbidden) {
			t.Fatalf("Connection error = %v, want ErrForbidden", err)
		}
		got := rec.only(t)
		if got.Permission != PermConnDelete+","+PermConnCreate || got.Reason != DenyReasonMissingPermission || got.ResourceType != "connection" || got.ResourceID != reqConn {
			t.Fatalf("denial = %+v", got)
		}
	})

	t.Run("empty anyOf grants nothing", func(t *testing.T) {
		req, rec, _ := newRecordingRequirer()
		if _, _, err := req.Connection(ctx, accountPrincipal(reqAccount), ref); !errors.Is(err, ErrForbidden) {
			t.Fatalf("Connection error = %v, want ErrForbidden", err)
		}
		if got := rec.only(t); got.Reason != DenyReasonMissingPermission || got.Permission != "" {
			t.Fatalf("denial = %+v", got)
		}
	})
}

func TestRequirerEffectivePermissionsNarrowedByCredential(t *testing.T) {
	ctx := context.Background()
	dir, base := newRequireFixture()
	policy := listPolicy{fakePolicy: base, effective: []string{PermWsRead, PermWsWrite, PermWsDelete}}
	req := NewRequirer(dir, policy)

	got, err := req.EffectivePermissions(ctx, accountPrincipal(reqAccount), reqOrg, "org", "workspace", reqWorkspace)
	if err != nil || !slices.Equal(got, policy.effective) {
		t.Fatalf("unlimited EffectivePermissions = %v, %v; want %v", got, err, policy.effective)
	}

	ceiled := accountPrincipal(reqAccount)
	ceiled.Ceiling = &ScopeSet{Permissions: []string{PermWsRead, PermWsDelete, PermOrgDelete}}
	got, err = req.EffectivePermissions(ctx, ceiled, reqOrg, "org", "workspace", reqWorkspace)
	if err != nil || !slices.Equal(got, []string{PermWsRead, PermWsDelete}) {
		t.Fatalf("ceiled EffectivePermissions = %v, %v", got, err)
	}

	bound := accountPrincipal(reqAccount)
	bound.OrgBinding = boundTo(2)
	got, err = req.EffectivePermissions(ctx, bound, reqOrg, "org", "workspace", reqWorkspace)
	if err != nil || got == nil || len(got) != 0 {
		t.Fatalf("bound to another org EffectivePermissions = %#v, %v; want empty", got, err)
	}
}

func TestScopeSetAllows(t *testing.T) {
	var unlimited *ScopeSet
	if !unlimited.Allows(PermOrgDelete) {
		t.Fatal("nil ScopeSet must impose no limit")
	}
	if (&ScopeSet{}).Allows(PermOrgRead) {
		t.Fatal("empty ScopeSet must admit nothing")
	}
	set := &ScopeSet{Permissions: []string{PermOrgRead}}
	if !set.Allows(PermOrgRead) || set.Allows(PermOrgDelete) {
		t.Fatal("ScopeSet must admit exactly its permissions")
	}
}

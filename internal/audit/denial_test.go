package audit

import (
	"context"
	"errors"
	"testing"

	"github.com/sqlwarden/internal/access"
)

func TestDenialRecorderWritesDeniedEvent(t *testing.T) {
	var got []Event
	writer := WriterFunc(func(_ context.Context, e Event) error {
		got = append(got, e)
		return nil
	})
	NewDenialRecorder(writer, nil).RecordDenial(context.Background(), access.Denial{
		Principal:    access.Principal{Subject: access.SubjectRef{Kind: access.SubjectAccount, ID: 7}},
		OrgID:        3,
		ResourceType: "workspace",
		ResourceID:   10,
		Permission:   access.PermWsRead,
		Reason:       access.DenyReasonMissingPermission,
	})
	if len(got) != 1 {
		t.Fatalf("events = %d, want 1", len(got))
	}
	e := got[0]
	if err := e.Validate(); err != nil {
		t.Fatal(err)
	}
	if e.Action != ActionAccessDenied || e.Outcome != OutcomeDenied || e.DecisionReason != access.DenyReasonMissingPermission {
		t.Fatalf("event = %+v", e)
	}
	if e.OrgID == nil || *e.OrgID != 3 || e.Resource != "workspace" || e.ResourceID != "10" {
		t.Fatalf("event target = %v %q %q", e.OrgID, e.Resource, e.ResourceID)
	}
	if e.Actor.SubjectID == nil || *e.Actor.SubjectID != 7 || e.Metadata["permission"] != access.PermWsRead {
		t.Fatalf("event actor/metadata = %+v %v", e.Actor, e.Metadata)
	}
}

func TestDenialRecorderSwallowsWriteErrors(t *testing.T) {
	writer := WriterFunc(func(context.Context, Event) error { return errors.New("down") })
	NewDenialRecorder(writer, nil).RecordDenial(context.Background(), access.Denial{Reason: access.DenyReasonNotOrgMember})
}

func TestDenialEventOmitsEmptyPermission(t *testing.T) {
	if e := DenialEvent(access.Denial{Reason: access.DenyReasonNotOrgMember}); e.Metadata != nil {
		t.Fatalf("metadata = %v, want nil", e.Metadata)
	}
}

func TestDenialEventNamesOnlyAKnownOrganization(t *testing.T) {
	if e := DenialEvent(access.Denial{Reason: access.DenyReasonGrantInvalid}); e.OrgID != nil {
		t.Fatalf("org id = %d, want nil", *e.OrgID)
	}
	if e := DenialEvent(access.Denial{OrgID: 7}); e.OrgID == nil || *e.OrgID != 7 {
		t.Fatalf("org id = %v, want 7", e.OrgID)
	}
}

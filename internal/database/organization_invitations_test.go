package database

import (
	"context"
	"testing"
	"time"
)

func TestMarkOrganizationInvitationAccepted(t *testing.T) {
	for _, driver := range testDrivers() {
		t.Run(driver, func(t *testing.T) {
			db := newTestDB(t, driver)
			ctx := context.Background()
			alice, bob := testUsers["alice"].id, testUsers["bob"].id
			orgID := seedOwnedOrg(t, db, "invite-accept-"+driver, alice)
			future := time.Now().Add(time.Hour)

			insert := func(label string, expiresAt time.Time) OrganizationInvitation {
				t.Helper()
				inv, err := db.InsertOrganizationInvitation(ctx, orgID, label+"@example.com", "hash-"+driver+"-"+label, alice, expiresAt)
				if err != nil {
					t.Fatal(err)
				}
				return inv
			}

			t.Run("pending invitation is accepted once", func(t *testing.T) {
				inv := insert("pending", future)
				accepted, err := db.MarkOrganizationInvitationAcceptedWithExecutor(ctx, db, inv.ID, bob)
				if err != nil || !accepted {
					t.Fatalf("accept = %v, %v", accepted, err)
				}
				got, found, err := db.GetOrganizationInvitation(ctx, orgID, inv.ID)
				if err != nil || !found {
					t.Fatalf("get = %v, %v", found, err)
				}
				if got.AcceptedAt == nil || got.AcceptedByAccountID == nil || *got.AcceptedByAccountID != bob {
					t.Fatalf("invitation = %+v", got)
				}

				again, err := db.MarkOrganizationInvitationAcceptedWithExecutor(ctx, db, inv.ID, alice)
				if err != nil || again {
					t.Fatalf("second accept = %v, %v", again, err)
				}
				got, _, _ = db.GetOrganizationInvitation(ctx, orgID, inv.ID)
				if *got.AcceptedByAccountID != bob {
					t.Fatalf("accepted_by changed to %d", *got.AcceptedByAccountID)
				}
			})

			t.Run("expired invitation is not accepted", func(t *testing.T) {
				inv := insert("expired", time.Now().Add(-time.Minute))
				accepted, err := db.MarkOrganizationInvitationAcceptedWithExecutor(ctx, db, inv.ID, bob)
				if err != nil || accepted {
					t.Fatalf("accept = %v, %v", accepted, err)
				}
				got, _, _ := db.GetOrganizationInvitation(ctx, orgID, inv.ID)
				if got.AcceptedAt != nil {
					t.Fatal("expired invitation was marked accepted")
				}
			})

			t.Run("revoked invitation is not accepted", func(t *testing.T) {
				inv := insert("revoked", future)
				if revoked, err := db.RevokeOrganizationInvitation(ctx, orgID, inv.ID); err != nil || !revoked {
					t.Fatalf("revoke = %v, %v", revoked, err)
				}
				accepted, err := db.MarkOrganizationInvitationAcceptedWithExecutor(ctx, db, inv.ID, bob)
				if err != nil || accepted {
					t.Fatalf("accept = %v, %v", accepted, err)
				}
				got, _, _ := db.GetOrganizationInvitation(ctx, orgID, inv.ID)
				if got.AcceptedAt != nil {
					t.Fatal("revoked invitation was marked accepted")
				}
			})

			t.Run("unknown invitation is not accepted", func(t *testing.T) {
				accepted, err := db.MarkOrganizationInvitationAcceptedWithExecutor(ctx, db, "missing", bob)
				if err != nil || accepted {
					t.Fatalf("accept = %v, %v", accepted, err)
				}
			})
		})
	}
}

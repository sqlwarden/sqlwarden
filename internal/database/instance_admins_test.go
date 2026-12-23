package database

import (
	"context"
	"errors"
	"testing"
)

func TestInstanceAdminsLifecycle(t *testing.T) {
	for _, driver := range testDrivers() {
		t.Run(driver, func(t *testing.T) {
			db := newTestDB(t, driver)
			ctx := context.Background()

			assertInstanceAdminCount(t, db, 0)

			first := testUsers["alice"]
			second := testUsers["bob"]

			if err := db.InsertInstanceAdmin(ctx, first.id); err != nil {
				t.Fatal(err)
			}
			if err := db.InsertInstanceAdmin(ctx, second.id); err != nil {
				t.Fatal(err)
			}
			if err := db.InsertInstanceAdmin(ctx, first.id); err != nil {
				t.Fatal(err)
			}

			isAdmin, err := db.IsInstanceAdmin(ctx, first.id)
			if err != nil {
				t.Fatal(err)
			}
			if !isAdmin {
				t.Fatal("expected seeded account to be an instance administrator")
			}

			assertInstanceAdminCount(t, db, 2)

			admins, err := db.ListInstanceAdminsPage(ctx, ListInstanceAdminsParams{
				Sort:     "created_at",
				Order:    "asc",
				Page:     1,
				PageSize: 10,
			})
			if err != nil {
				t.Fatal(err)
			}
			if admins.Total != 2 {
				t.Fatalf("expected 2 instance administrators total, got %d", admins.Total)
			}
			if len(admins.Items) != 2 {
				t.Fatalf("expected 2 instance administrators on first page, got %d", len(admins.Items))
			}
			if admins.Items[0].Account == nil || admins.Items[1].Account == nil {
				t.Fatal("expected related accounts to be loaded")
			}

			removed, err := db.RemoveInstanceAdmin(ctx, 999999)
			if err != nil || removed {
				t.Fatalf("account that is not an instance administrator removed = %v, %v", removed, err)
			}
			removed, err = db.RemoveInstanceAdmin(ctx, first.id)
			if err != nil || !removed {
				t.Fatalf("removed = %v, %v", removed, err)
			}

			isAdmin, err = db.IsInstanceAdmin(ctx, first.id)
			if err != nil {
				t.Fatal(err)
			}
			if isAdmin {
				t.Fatal("expected account to be removed from instance administrators")
			}
		})
	}
}

func assertInstanceAdminCount(t *testing.T, db *DB, want int) {
	t.Helper()
	count, err := db.CountInstanceAdmins(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if count != want {
		t.Fatalf("expected %d instance administrators, got %d", want, count)
	}
	exists, err := db.HasAnyInstanceAdmin(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if exists != (want > 0) {
		t.Fatalf("instance administrators exist = %v with %d administrators", exists, want)
	}
}

func TestRemoveInstanceAdminRejectsLastAdmin(t *testing.T) {
	for _, driver := range testDrivers() {
		t.Run(driver, func(t *testing.T) {
			db := newTestDB(t, driver)
			ctx := context.Background()

			admin := testUsers["alice"]
			if err := db.InsertInstanceAdmin(ctx, admin.id); err != nil {
				t.Fatal(err)
			}

			_, err := db.RemoveInstanceAdmin(ctx, admin.id)
			if !errors.Is(err, ErrLastInstanceAdmin) {
				t.Fatalf("expected ErrLastInstanceAdmin, got %v", err)
			}

			isAdmin, err := db.IsInstanceAdmin(ctx, admin.id)
			if err != nil {
				t.Fatal(err)
			}
			if !isAdmin {
				t.Fatal("expected the last instance administrator to remain")
			}
		})
	}
}

func TestListInstanceAdminsPage_SupportsPaginationAndSort(t *testing.T) {
	t.Parallel()
	for _, driver := range testDrivers() {
		t.Run(driver, func(t *testing.T) {
			db := newTestDB(t, driver)
			ctx := context.Background()

			if err := db.InsertInstanceAdmin(ctx, testUsers["alice"].id); err != nil {
				t.Fatal(err)
			}
			if err := db.InsertInstanceAdmin(ctx, testUsers["bob"].id); err != nil {
				t.Fatal(err)
			}

			result, err := db.ListInstanceAdminsPage(ctx, ListInstanceAdminsParams{
				Sort:     "account_id",
				Order:    "desc",
				Page:     1,
				PageSize: 1,
			})
			if err != nil {
				t.Fatal(err)
			}
			if result.Total != 2 {
				t.Fatalf("expected total=2, got %d", result.Total)
			}
			if len(result.Items) != 1 {
				t.Fatalf("expected 1 item, got %d", len(result.Items))
			}
			want := testUsers["alice"].id
			if testUsers["bob"].id > want {
				want = testUsers["bob"].id
			}
			if result.Items[0].AccountID != want {
				t.Fatalf("expected highest account id first, got %d", result.Items[0].AccountID)
			}
		})
	}
}

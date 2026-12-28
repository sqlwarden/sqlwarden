package database

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestAgentActionDefaults(t *testing.T) {
	for _, driver := range testDrivers() {
		t.Run(driver, func(t *testing.T) {
			check := func(db *DB, seconds int64, rate int) {
				t.Helper()
				if err := db.MigrateUp(); err != nil {
					t.Fatal(err)
				}
				got, ok, err := db.GetInstanceSettings(t.Context())
				if err != nil || !ok || got.AgentSessionIdleSeconds != 600 || got.AgentTransactionIdleSeconds != 120 || got.AgentMaxActionSeconds != seconds || got.AgentMaxActionsPerMinute != rate {
					t.Fatalf("limits = %d, %d: %v", got.AgentMaxActionSeconds, got.AgentMaxActionsPerMinute, err)
				}
			}
			check(newTestDB(t, driver), 60, 500)
			check(newTestDBAtVersion(t, driver, 49), 60, 500)
			for _, pair := range [][2]int{{15, 30}, {42, 50}} {
				db := newTestDBAtVersion(t, driver, 52)
				if _, err := db.ExecContext(t.Context(), `INSERT INTO organizations (id,slug,name) VALUES (1,'org','Org'); INSERT INTO organization_runtime_settings (org_id,agent_max_action_seconds,agent_max_actions_per_minute) VALUES (1,15,30)`); err != nil {
					t.Fatal(err)
				}
				if _, err := db.ExecContext(t.Context(), `UPDATE instance_settings SET agent_max_action_seconds = ?, agent_max_actions_per_minute = ?`, pair[0], pair[1]); err != nil {
					t.Fatal(err)
				}
				check(db, int64(pair[0]), pair[1])
				check(db, int64(pair[0]), pair[1])
				org, ok, err := db.GetOrganizationRuntimeSettings(t.Context(), 1)
				if err != nil || !ok || org.AgentMaxActionSeconds == nil || *org.AgentMaxActionSeconds != 15 || org.AgentMaxActionsPerMinute == nil || *org.AgentMaxActionsPerMinute != 30 {
					t.Fatalf("lost organization limits: %v", err)
				}
				if _, err := db.ExecContext(t.Context(), `DELETE FROM instance_settings; INSERT INTO instance_settings (id,instance_name) VALUES (1,'test')`); err != nil {
					t.Fatal(err)
				}
				check(db, 60, 500)
			}
		})
	}
}

func TestMigration54AgentIdle(t *testing.T) {
	for _, driver := range testDrivers() {
		t.Run(driver, func(t *testing.T) {
			ctx := t.Context()
			for _, db := range []*DB{newTestDB(t, driver), newTestDBAtVersion(t, driver, 53)} {
				if err := db.MigrateUp(); err != nil {
					t.Fatal(err)
				}
				in, found, err := db.GetInstanceSettings(ctx)
				if err != nil || !found || in.AgentSessionIdleSeconds != 600 || in.AgentTransactionIdleSeconds != 120 {
					t.Fatalf("bad idle defaults: %v", err)
				}
				migrateTestDBToVersion(t, db, 53)
				migrateTestDBToVersion(t, db, 54)
				for _, key := range []string{"agent_session_idle_seconds", "agent_transaction_idle_seconds"} {
					if _, err := db.ExecContext(ctx, "UPDATE instance_settings SET "+key+"=0"); err == nil {
						t.Fatal("invalid idle setting accepted", key)
					}
				}
			}
		})
	}
}

func TestMigration50AgentLimits(t *testing.T) {
	for _, driver := range testDrivers() {
		t.Run(driver, func(t *testing.T) {
			db := newTestDBAtVersion(t, driver, 48)
			ctx := t.Context()
			_, err := db.ExecContext(ctx, `INSERT INTO organizations (id,slug,name) VALUES (1,'org','Org');
				INSERT INTO organization_runtime_settings (org_id,query_max_result_rows) VALUES (1,10);`)
			if err != nil {
				t.Fatal(err)
			}
			for i := range 2 {
				if i == 1 {
					migrateTestDBToVersion(t, db, 48)
				}
				migrateTestDBToVersion(t, db, 50)
				var in InstanceSettings
				err := db.NewRaw("SELECT * FROM instance_settings WHERE id=1").Scan(ctx, &in)
				if err != nil || in.AgentMaxSessionsPerGrant != 2 || in.AgentMaxSessionsPerAccount != 4 || in.AgentMaxSessionsPerConnection != 20 ||
					in.AgentMaxActionSeconds != 15 || in.AgentMaxResultRows != 500 || in.AgentMaxResultBytes != 10485760 || in.AgentMaxActionsPerMinute != 30 {
					t.Fatalf("instance defaults missing: %v", err)
				}
				var org OrganizationRuntimeSettings
				err = db.NewRaw("SELECT * FROM organization_runtime_settings WHERE org_id=1").Scan(ctx, &org)
				if err != nil || org.AgentMaxSessionsPerGrant != nil || org.AgentMaxSessionsPerAccount != nil || org.AgentMaxSessionsPerConnection != nil ||
					org.AgentMaxActionSeconds != nil || org.AgentMaxResultRows != nil || org.AgentMaxResultBytes != nil || org.AgentMaxActionsPerMinute != nil || org.QueryMaxResultRows == nil || *org.QueryMaxResultRows != 10 {
					t.Fatalf("organization overrides not preserved: %v", err)
				}
				for _, table := range []string{"instance_settings", "organization_runtime_settings"} {
					for _, key := range []string{"sessions_per_grant", "sessions_per_account", "sessions_per_connection", "action_seconds", "result_rows", "result_bytes", "actions_per_minute"} {
						if _, err := db.ExecContext(ctx, "UPDATE "+table+" SET agent_max_"+key+" = 0"); err == nil {
							t.Errorf("%s accepted zero for %s", table, key)
						}
					}
				}
			}
		})
	}
}

func TestInstanceSettingsMigrationCreatesCanonicalDefaults(t *testing.T) {
	for _, driver := range testDrivers() {
		driver := driver
		t.Run(driver, func(t *testing.T) {
			t.Parallel()
			db := newTestDB(t, driver)
			settings, found, err := db.GetInstanceSettings(context.Background())
			if err != nil || !found {
				t.Fatalf("get settings: found=%v err=%v", found, err)
			}
			want := DefaultInstanceSettings()
			if settings.InstanceName != want.InstanceName ||
				settings.JWTAccessTokenTTLSeconds != want.JWTAccessTokenTTLSeconds ||
				settings.QueryMaxResultRows != want.QueryMaxResultRows ||
				settings.QueryCursorPageSize != want.QueryCursorPageSize ||
				settings.FileRevisionsKeepLatest != want.FileRevisionsKeepLatest ||
				settings.LogLevel != want.LogLevel ||
				settings.DatabaseQueryTracingEnabled != want.DatabaseQueryTracingEnabled ||
				settings.AccessLogsEnabled != want.AccessLogsEnabled ||
				settings.JobsWorkerCount != want.JobsWorkerCount ||
				settings.JobsPollIntervalSeconds != want.JobsPollIntervalSeconds ||
				settings.JobsClaimLeaseSeconds != want.JobsClaimLeaseSeconds ||
				settings.JobsCompletedRetentionSeconds != want.JobsCompletedRetentionSeconds ||
				settings.SMTPEnabled || settings.SMTPPort != want.SMTPPort || settings.SMTPPasswordEncrypted != "" ||
				settings.SQLiteLocalTargetsEnabled != want.SQLiteLocalTargetsEnabled ||
				settings.SQLiteInMemoryTargetsEnabled != want.SQLiteInMemoryTargetsEnabled {
				t.Fatalf("unexpected migration defaults: %+v", settings)
			}
			if !settings.SQLiteLocalTargetsEnabled {
				t.Fatal("expected sqlite local targets to be enabled by default")
			}
			if settings.SQLiteInMemoryTargetsEnabled {
				t.Fatal("expected sqlite in-memory targets to be disabled by default")
			}
		})
	}
}

func TestInitializeInstanceBaseURLOnlySetsEmptyValue(t *testing.T) {
	for _, driver := range testDrivers() {
		driver := driver
		t.Run(driver, func(t *testing.T) {
			t.Parallel()
			db := newTestDB(t, driver)
			ctx := context.Background()

			settings, err := db.InitializeInstanceBaseURL(ctx, "https://first.example.com")
			if err != nil {
				t.Fatal(err)
			}
			if settings.BaseURL != "https://first.example.com" {
				t.Fatalf("base URL = %q", settings.BaseURL)
			}

			settings, err = db.InitializeInstanceBaseURL(ctx, "https://second.example.com")
			if err != nil {
				t.Fatal(err)
			}
			if settings.BaseURL != "https://first.example.com" {
				t.Fatalf("bootstrap URL overwrote runtime value: %q", settings.BaseURL)
			}
		})
	}
}

func TestOrganizationRuntimeSettingsUpsert(t *testing.T) {
	for _, driver := range testDrivers() {
		driver := driver
		t.Run(driver, func(t *testing.T) {
			t.Parallel()
			db := newTestDB(t, driver)
			ctx := context.Background()
			org, err := db.InsertOrg(ctx, "runtime-settings-"+driver, "Runtime Settings")
			if err != nil {
				t.Fatal(err)
			}
			rows := 100
			revisions := false
			stored, err := db.UpsertOrganizationRuntimeSettings(ctx, OrganizationRuntimeSettings{
				OrgID:                org.ID,
				QueryMaxResultRows:   &rows,
				FileRevisionsEnabled: &revisions,
			})
			if err != nil {
				t.Fatal(err)
			}
			if stored.QueryMaxResultRows == nil || *stored.QueryMaxResultRows != rows || stored.FileRevisionsEnabled == nil || *stored.FileRevisionsEnabled {
				t.Fatalf("unexpected stored overrides: %+v", stored)
			}
			stored.QueryMaxResultRows = nil
			stored, err = db.UpsertOrganizationRuntimeSettings(ctx, stored)
			if err != nil {
				t.Fatal(err)
			}
			if stored.QueryMaxResultRows != nil {
				t.Fatalf("expected cleared override, got %+v", stored)
			}
		})
	}
}

func TestInstanceSettingsUpsert(t *testing.T) {
	for _, driver := range testDrivers() {
		driver := driver
		t.Run(driver, func(t *testing.T) {
			t.Parallel()

			db := newTestDB(t, driver)

			settings, found, err := db.GetInstanceSettings(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			if !found {
				t.Fatal("expected migration-created instance settings row")
			}

			settings.InstanceName = "Demo Instance"
			settings.InstanceDescription = "A shared SQLWarden instance."
			settings.SupportEmail = "support@example.com"
			settings.BaseURL = "https://sqlwarden.example.com"
			settings.SQLiteLocalTargetsEnabled = false
			settings.SQLiteInMemoryTargetsEnabled = true
			settings.LogLevel = "debug"
			settings.DatabaseQueryTracingEnabled = true
			settings.AccessLogsEnabled = true
			settings.QueryCursorPageSize = 75
			settings.JobsWorkerCount = 4
			settings.SMTPHost = "smtp.example.com"
			settings.SMTPUsername = "mailer"
			settings.SMTPPasswordEncrypted = "encrypted-secret"
			settings.SMTPFrom = "SQLWarden <noreply@example.com>"
			settings, err = db.UpsertInstanceSettings(context.Background(), settings)
			if err != nil {
				t.Fatal(err)
			}
			if settings.InstanceName != "Demo Instance" {
				t.Fatalf("expected instance name to persist, got %q", settings.InstanceName)
			}
			if settings.InstanceDescription != "A shared SQLWarden instance." {
				t.Fatalf("expected instance description to persist, got %q", settings.InstanceDescription)
			}
			if settings.SupportEmail != "support@example.com" {
				t.Fatalf("expected support email to persist, got %q", settings.SupportEmail)
			}
			if settings.BaseURL != "https://sqlwarden.example.com" {
				t.Fatalf("expected base URL to persist, got %q", settings.BaseURL)
			}
			if settings.LogLevel != "debug" || !settings.DatabaseQueryTracingEnabled || !settings.AccessLogsEnabled || settings.QueryCursorPageSize != 75 || settings.JobsWorkerCount != 4 || settings.SMTPPasswordEncrypted != "encrypted-secret" {
				t.Fatalf("expected runtime operations to persist, got %+v", settings)
			}
			if settings.SQLiteLocalTargetsEnabled {
				t.Fatal("expected sqlite local targets to be disabled")
			}
			if !settings.SQLiteInMemoryTargetsEnabled {
				t.Fatal("expected sqlite in-memory targets to be enabled")
			}

			settings, found, err = db.GetInstanceSettings(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			if !found || settings.SQLiteLocalTargetsEnabled || !settings.SQLiteInMemoryTargetsEnabled {
				t.Fatalf("expected persisted disabled settings, got %+v found=%v", settings, found)
			}

			settings.InstanceName = "Updated Instance"
			settings.InstanceDescription = ""
			settings.SupportEmail = ""
			settings.BaseURL = "https://updated.example.com"
			settings, err = db.UpsertInstanceSettings(context.Background(), settings)
			if err != nil {
				t.Fatal(err)
			}
			if settings.InstanceName != "Updated Instance" {
				t.Fatalf("expected updated instance name, got %q", settings.InstanceName)
			}
		})
	}
}

func TestUpsertInstanceSettings_QueryHistoryFields(t *testing.T) {
	for _, driver := range testDrivers() {
		driver := driver
		t.Run(driver, func(t *testing.T) {
			t.Parallel()

			db := newTestDB(t, driver)
			ctx := context.Background()

			settings, found, err := db.GetInstanceSettings(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if !found {
				t.Fatal("expected migration-created instance settings row")
			}

			settings.QueryHistoryMode = "off"
			settings.QueryHistoryRetentionCount = 50
			settings.QueryFavoritesMode = "backend"
			saved, err := db.UpsertInstanceSettings(ctx, settings)
			if err != nil {
				t.Fatal(err)
			}
			if saved.QueryHistoryMode != "off" || saved.QueryHistoryRetentionCount != 50 || saved.QueryFavoritesMode != "backend" {
				t.Fatalf("expected query history fields to persist, got %+v", saved)
			}

			reloaded, found, err := db.GetInstanceSettings(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if !found || reloaded.QueryHistoryMode != "off" || reloaded.QueryHistoryRetentionCount != 50 || reloaded.QueryFavoritesMode != "backend" {
				t.Fatalf("expected persisted query history fields, got %+v found=%v", reloaded, found)
			}

			org, err := db.InsertOrg(ctx, "runtime-settings-query-history-"+driver, "Runtime Settings QH")
			if err != nil {
				t.Fatal(err)
			}
			mode := "local"
			count := 25
			stored, err := db.UpsertOrganizationRuntimeSettings(ctx, OrganizationRuntimeSettings{
				OrgID:                      org.ID,
				QueryHistoryMode:           &mode,
				QueryHistoryRetentionCount: &count,
			})
			if err != nil {
				t.Fatal(err)
			}
			if stored.QueryHistoryMode == nil || *stored.QueryHistoryMode != "local" ||
				stored.QueryHistoryRetentionCount == nil || *stored.QueryHistoryRetentionCount != 25 {
				t.Fatalf("expected org override to persist, got %+v", stored)
			}

			stored.QueryHistoryMode = nil
			stored, err = db.UpsertOrganizationRuntimeSettings(ctx, stored)
			if err != nil {
				t.Fatal(err)
			}
			if stored.QueryHistoryMode != nil {
				t.Fatalf("expected cleared override, got %+v", stored)
			}
		})
	}
}

// overlapUpdates runs first until it is inside its update, starts second,
// gives second time to reach the store, then lets first finish. Both
// updates must apply.
func overlapUpdates(t *testing.T, first func(hold func()) error, second func() error) {
	t.Helper()
	entered := make(chan struct{})
	release := make(chan struct{})
	firstErr := make(chan error, 1)
	go func() {
		firstErr <- first(func() {
			close(entered)
			<-release
		})
	}()
	<-entered
	secondErr := make(chan error, 1)
	go func() { secondErr <- second() }()
	time.Sleep(200 * time.Millisecond)
	close(release)
	if err := <-firstErr; err != nil {
		t.Fatalf("first update: %v", err)
	}
	if err := <-secondErr; err != nil {
		t.Fatalf("second update: %v", err)
	}
}

func TestUpdateInstanceSettingsKeepsOverlappingChanges(t *testing.T) {
	for _, driver := range testDrivers() {
		t.Run(driver, func(t *testing.T) {
			db := newTestDB(t, driver)
			ctx := context.Background()

			overlapUpdates(t,
				func(hold func()) error {
					_, err := db.UpdateInstanceSettings(ctx, func(current InstanceSettings, _ bool) (InstanceSettings, error) {
						hold()
						current.InstanceName = "Renamed"
						return current, nil
					})
					return err
				},
				func() error {
					_, err := db.UpdateInstanceSettings(ctx, func(current InstanceSettings, _ bool) (InstanceSettings, error) {
						current.SupportEmail = "support@example.com"
						return current, nil
					})
					return err
				},
			)

			got, _, err := db.GetInstanceSettings(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if got.InstanceName != "Renamed" || got.SupportEmail != "support@example.com" {
				t.Fatalf("lost update: instance_name=%q support_email=%q", got.InstanceName, got.SupportEmail)
			}
		})
	}
}

func TestUpdateInstanceSettingsRollsBackOnError(t *testing.T) {
	for _, driver := range testDrivers() {
		t.Run(driver, func(t *testing.T) {
			t.Parallel()
			db := newTestDB(t, driver)
			ctx := context.Background()
			refused := errors.New("refused")

			_, err := db.UpdateInstanceSettings(ctx, func(current InstanceSettings, _ bool) (InstanceSettings, error) {
				current.InstanceName = "Never stored"
				return current, refused
			})
			if !errors.Is(err, refused) {
				t.Fatalf("err = %v, want %v", err, refused)
			}
			got, _, err := db.GetInstanceSettings(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if got.InstanceName != DefaultInstanceSettings().InstanceName {
				t.Fatalf("instance_name = %q after refused update", got.InstanceName)
			}
		})
	}
}

func TestUpdateOrganizationRuntimeSettingsKeepsOverlappingChanges(t *testing.T) {
	for _, driver := range testDrivers() {
		t.Run(driver, func(t *testing.T) {
			db := newTestDB(t, driver)
			ctx := context.Background()
			org, err := db.InsertOrg(ctx, "overlap-settings-"+driver, "Overlap Settings")
			if err != nil {
				t.Fatal(err)
			}
			rows := 100
			revisions := false

			overlapUpdates(t,
				func(hold func()) error {
					_, err := db.UpdateOrganizationRuntimeSettings(ctx, org.ID, func(current OrganizationRuntimeSettings, found bool) (OrganizationRuntimeSettings, error) {
						if found || current.OrgID != org.ID {
							t.Errorf("first update saw found=%v org_id=%d", found, current.OrgID)
						}
						hold()
						current.QueryMaxResultRows = &rows
						return current, nil
					})
					return err
				},
				func() error {
					_, err := db.UpdateOrganizationRuntimeSettings(ctx, org.ID, func(current OrganizationRuntimeSettings, _ bool) (OrganizationRuntimeSettings, error) {
						current.FileRevisionsEnabled = &revisions
						return current, nil
					})
					return err
				},
			)

			got, found, err := db.GetOrganizationRuntimeSettings(ctx, org.ID)
			if err != nil || !found {
				t.Fatalf("get overrides: found=%v err=%v", found, err)
			}
			if got.QueryMaxResultRows == nil || *got.QueryMaxResultRows != rows || got.FileRevisionsEnabled == nil || *got.FileRevisionsEnabled {
				t.Fatalf("lost update: %+v", got)
			}
		})
	}
}

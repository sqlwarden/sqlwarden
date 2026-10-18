package database

import (
	"strings"
	"testing"
)

func TestLockDriversCoverEveryOpenableDriver(t *testing.T) {
	for _, driver := range []string{"postgres", "sqlite"} {
		locks, err := driverLocksFor(driver)
		if err != nil {
			t.Fatalf("driverLocksFor(%q) error = %v", driver, err)
		}
		if locks.setup == nil || locks.migration == nil {
			t.Fatalf("driverLocksFor(%q) = %+v; every driver must supply setup and migration locks", driver, locks)
		}
		if locks.migration(nil) == nil {
			t.Fatalf("driverLocksFor(%q) migration factory returned nil", driver)
		}
	}
}

func TestDriverLocksForNamesSupportedDrivers(t *testing.T) {
	_, err := driverLocksFor("mysql")
	if err == nil {
		t.Fatal("driverLocksFor() accepted an unsupported driver")
	}
	for _, want := range []string{`"mysql"`, "postgres", "sqlite"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("driverLocksFor() error = %q, want it to mention %s", err, want)
		}
	}
}

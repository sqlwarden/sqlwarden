//go:build integration

package services

import (
	"fmt"
	"testing"
	"time"

	"github.com/moby/moby/api/types/network"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/wait"
)

func TestMCPAutoCommitOracle(t *testing.T) {
	dsn, _ := startMCPOracle(t)
	checkAutoCommitTarget(t, "oracle", "oracle", dsn, "SELECT SYS_CONTEXT('USERENV','SID') FROM DUAL", false)
}

func startMCPOracle(t *testing.T) (dsn, endpoint string) {
	t.Helper()
	const image = "gvenzl/oracle-free:23-slim-faststart"
	const url = "oracle://warden:warden@%s/FREEPDB1"
	port := "1521/tcp"
	target, err := testcontainers.Run(t.Context(), image,
		testcontainers.WithEnv(map[string]string{"ORACLE_PASSWORD": "warden_sys", "APP_USER": "warden", "APP_USER_PASSWORD": "warden"}),
		testcontainers.WithExposedPorts(port),
		testcontainers.WithWaitStrategy(wait.ForSQL(port, "oracle", func(host string, mapped network.Port) string {
			return fmt.Sprintf(url, host+":"+mapped.Port())
		}).WithQuery("SELECT 1 FROM DUAL").WithStartupTimeout(4*time.Minute)))
	testcontainers.CleanupContainer(t, target)
	mustFor(t)(err)
	endpoint, err = target.PortEndpoint(t.Context(), port, "")
	mustFor(t)(err)
	return fmt.Sprintf(url, endpoint), endpoint
}

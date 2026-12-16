package config

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// Run only against a disposable synthetic MySQL instance.
func TestOpenPlanningDatabaseMySQLAuthFailureIsSilent(t *testing.T) {
	host := os.Getenv("DF_PLANNING_MYSQL_HOST")
	if host == "" {
		t.Skip("isolated MySQL required")
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestOpenPlanningDatabaseAuthProcessHelper$")
	cmd.Env = append(os.Environ(), "DF_PLANNING_AUTH_HELPER=1")
	out, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatal("invalid synthetic credentials unexpectedly accepted")
	}
	text := string(out)
	if !strings.Contains(text, "metadata unavailable") || strings.Contains(text, host) || strings.Contains(text, "synthetic-bad-user") || strings.Contains(text, "synthetic-bad-secret") {
		t.Fatal("authentication failure output was not sanitized")
	}
}

func TestOpenPlanningDatabaseAuthProcessHelper(t *testing.T) {
	if os.Getenv("DF_PLANNING_AUTH_HELPER") != "1" {
		return
	}
	cfg := &Config{Database: DatabaseConfig{Host: os.Getenv("DF_PLANNING_MYSQL_HOST"), Port: "3306", Database: "df_contract", Username: "synthetic-bad-user", Password: "synthetic-bad-secret"}}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_, err := OpenPlanningDatabase(ctx, cfg)
	if err == nil {
		os.Exit(0)
	}
	fmt.Fprintln(os.Stderr, err)
	os.Exit(23)
}

package config

import (
	"context"
	"fmt"
	"net"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

func TestOpenPlanningDatabaseStalledHandshakeIsBoundedAndSilent(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	done := make(chan struct{})
	defer close(done)
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		<-done // Deliberately never send a MySQL handshake.
	}()
	_, port, err := net.SplitHostPort(listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestOpenPlanningDatabaseProcessHelper$")
	cmd.Env = append(os.Environ(), "DF_PLANNING_TEST_HELPER=1", "DF_PLANNING_TEST_PORT="+port)
	start := time.Now()
	output, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatal("stalled handshake unexpectedly succeeded")
	}
	if elapsed := time.Since(start); elapsed > 3*time.Second {
		t.Fatalf("stalled handshake exceeded bound: %s", elapsed)
	}
	text := string(output)
	if !strings.Contains(text, "metadata unavailable") || strings.Contains(text, "synthetic-secret") || strings.Contains(text, "synthetic-user") || strings.Contains(text, "127.0.0.1") || strings.Contains(text, port) {
		t.Fatal("failure output was not sanitized")
	}
}

func TestOpenPlanningDatabaseProcessHelper(t *testing.T) {
	if os.Getenv("DF_PLANNING_TEST_HELPER") != "1" {
		return
	}
	cfg := &Config{Database: DatabaseConfig{Host: "127.0.0.1", Port: os.Getenv("DF_PLANNING_TEST_PORT"), Database: "synthetic_db", Username: "synthetic-user", Password: "synthetic-secret"}}
	ctx, cancel := context.WithTimeout(context.Background(), 250*time.Millisecond)
	defer cancel()
	_, err := OpenPlanningDatabase(ctx, cfg)
	if err == nil {
		os.Exit(0)
	}
	fmt.Fprintln(os.Stderr, err)
	os.Exit(23)
}

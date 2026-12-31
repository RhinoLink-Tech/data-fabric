package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestIngressDemoOptIn(t *testing.T) {
	if engine, err := openPermissionDemo(t.Context(), ""); engine != nil || err != nil {
		t.Fatal("disabled demo must not open a database")
	}
	path := filepath.Join(t.TempDir(), "secret-dsn")
	for _, input := range []string{"", "secret\nextra", "secret\rvalue", "secret\x00", strings.Repeat("secret", 2048), "postgres://demo:secret@localhost/wrong_db\n"} {
		if err := os.WriteFile(path, []byte(input), 0600); err != nil {
			t.Fatal(err)
		}
		if engine, err := openPermissionDemo(t.Context(), path); engine != nil || err == nil || strings.Contains(err.Error(), "secret") {
			t.Fatal("accepted or disclosed an invalid DSN")
		}
	}
}

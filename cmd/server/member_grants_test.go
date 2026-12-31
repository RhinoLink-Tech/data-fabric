package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/RhinoLink-Tech/data-fabric/internal/config"
)

func TestMemberGrantsStartup(t *testing.T) {
	var cfg config.Config
	if err := configureMemberGrants(&cfg, nil); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "grants.json")
	cfg.MCP.GrantDirectoryFile = path
	if err := configureMemberGrants(&cfg, nil); err == nil || !strings.Contains(err.Error(), "OIDC") {
		t.Fatalf("unsafe deployment: %v", err)
	}
	cfg.Security.EnableAuth = true
	cfg.Security.EnforceReadOnly = true
	cfg.Audit.Enabled = true
	cfg.TableAuthorization.Enabled = true
	cfg.MCP.Transport = config.MCPTransportStreamableHTTP
	cfg.MCP.AuthMode = config.MCPAuthModeOIDC
	if err := configureMemberGrants(&cfg, nil); err == nil {
		t.Fatal("missing directory accepted")
	}
	for _, raw := range []string{"{}", strings.Repeat("x", 1<<20+1)} {
		if err := os.WriteFile(path, []byte(raw), 0600); err != nil {
			t.Fatal(err)
		}
		if err := configureMemberGrants(&cfg, nil); err == nil || strings.Contains(err.Error(), "metadata validation") {
			t.Fatalf("invalid grant directory: %v", err)
		}
	}
}

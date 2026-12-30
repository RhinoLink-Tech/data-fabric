package main

import (
	"errors"
	"io"
	"os"
	"strings"

	"github.com/RhinoLink-Tech/data-fabric/internal/config"
	"github.com/RhinoLink-Tech/data-fabric/internal/mcp"
	"github.com/RhinoLink-Tech/data-fabric/internal/security"
)

// Only the operator can configure the directory. Never accept its location,
// tenant, manager identity or physical source keys from an MCP request.
func configureMemberGrants(cfg *config.Config, srv *mcp.MCPServer) error {
	path := strings.TrimSpace(cfg.MCP.GrantDirectoryFile)
	if path == "" {
		return nil
	}
	if !cfg.Security.EnableAuth || !cfg.Security.EnforceReadOnly || !cfg.Audit.Enabled ||
		!cfg.TableAuthorization.Enabled || strings.TrimSpace(cfg.MCP.Transport) != config.MCPTransportStreamableHTTP ||
		!strings.EqualFold(strings.TrimSpace(cfg.MCP.AuthMode), config.MCPAuthModeOIDC) {
		return errors.New("member grants require authenticated read-only OIDC over streamable HTTP, auditing and managed table policies")
	}
	const maxSize = 1 << 20
	file, err := os.Open(path)
	if err != nil {
		return errors.New("cannot open member grant directory")
	}
	defer file.Close()
	raw, err := io.ReadAll(io.LimitReader(file, maxSize+1))
	if err != nil || len(raw) > maxSize {
		return errors.New("unreadable or oversized member grant directory")
	}
	directory, err := security.ParseGrantDirectory(raw)
	if err != nil {
		return err
	}
	return srv.EnableMemberGrants(directory)
}

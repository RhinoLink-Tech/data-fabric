package main

import (
	"errors"
	"os"
	"strings"

	"github.com/RhinoLink-Tech/data-fabric/internal/config"
)

// checkWorkbuddySharedCatalog validates the same protected file and egress
// policy used by the hosted self-service startup path. It never opens a
// metadata/source database or makes an identity-provider request.
func checkWorkbuddySharedCatalog(cfg *config.Config) (int, error) {
	if cfg == nil || !cfg.MCP.Enabled {
		return 0, errors.New("shared catalog preflight requires MCP mode")
	}
	if strings.TrimSpace(os.Getenv("DATA_FABRIC_WORKBUDDY_SELF_SERVICE")) != "true" {
		return 0, errors.New("shared catalog preflight requires WorkBuddy self-service")
	}
	workbuddy, err := readWorkbuddyConfig(cfg)
	if err != nil {
		return 0, err
	}
	if workbuddy == nil || workbuddy.policy == nil {
		return 0, errors.New("shared catalog preflight requires WorkBuddy onboarding")
	}
	path := strings.TrimSpace(os.Getenv("DATA_FABRIC_WORKBUDDY_SHARED_TEST_CATALOG"))
	if path == "" {
		return 0, errors.New("shared catalog path is not configured")
	}
	entries, err := loadSharedTestCatalog(path, workbuddy.policy)
	if err != nil {
		return 0, err
	}
	if len(entries) == 0 {
		return 0, errors.New("shared catalog is empty; review sample removal separately")
	}
	return len(entries), nil
}

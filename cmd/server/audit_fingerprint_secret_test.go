package main

import (
	"testing"

	"github.com/RhinoLink-Tech/data-fabric/internal/config"
)

// A dedicated audit.fingerprint_secret must win over the JWT secret so the two
// keys rotate independently, and an unset value must fall back to the JWT
// secret so existing deployments keep stable fingerprint digests on upgrade
// (S3).
func TestAuditFingerprintSecret(t *testing.T) {
	for _, tt := range []struct {
		name string
		cfg  *config.Config
		want string
	}{
		{name: "no secrets", cfg: &config.Config{}, want: ""},
		{name: "jwt fallback", cfg: &config.Config{Security: config.SecurityConfig{JWTSecret: "jwt-secret"}}, want: "jwt-secret"},
		{name: "jwt bytes preserved", cfg: &config.Config{Security: config.SecurityConfig{JWTSecret: " jwt-secret "}}, want: " jwt-secret "},
		{name: "dedicated key wins", cfg: &config.Config{Security: config.SecurityConfig{JWTSecret: "jwt-secret"}, Audit: config.AuditConfig{FingerprintSecret: "audit-secret"}}, want: "audit-secret"},
		{name: "blank dedicated falls back to jwt", cfg: &config.Config{Security: config.SecurityConfig{JWTSecret: "jwt-secret"}, Audit: config.AuditConfig{FingerprintSecret: "   "}}, want: "jwt-secret"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := auditFingerprintSecret(tt.cfg); got != tt.want {
				t.Errorf("auditFingerprintSecret() = %q, want %q", got, tt.want)
			}
		})
	}
}

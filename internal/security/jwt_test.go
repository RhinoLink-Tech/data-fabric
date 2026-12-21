package security

import (
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

// Tokens must round-trip the tenant claim (#9): it scopes every data-source
// authorization decision, so losing it in mint/validate would silently move
// a tenant user into the default bucket.

func newTestJWTManager() *JWTManager {
	return NewJWTManager("jwt-test-secret-0123456789abcdef0123456789", time.Hour)
}

func TestGenerateTokenRoundTripsTenantID(t *testing.T) {
	jm := newTestJWTManager()

	token, err := jm.GenerateToken("alice", "acme", "alice", []string{"user"})
	if err != nil {
		t.Fatalf("GenerateToken() error = %v", err)
	}
	claims, err := jm.ValidateToken(token)
	if err != nil {
		t.Fatalf("ValidateToken() error = %v", err)
	}
	if claims.UserID != "alice" || claims.Username != "alice" {
		t.Fatalf("claims identity = %q/%q", claims.UserID, claims.Username)
	}
	if claims.TenantID != "acme" {
		t.Fatalf("claims.TenantID = %q, want %q", claims.TenantID, "acme")
	}
	if claims.HasRole("user") != true {
		t.Fatalf("claims.Roles = %v", claims.Roles)
	}

	caller := CallerFromClaims(claims)
	if caller.TenantID != "acme" || caller.UserID != "alice" {
		t.Fatalf("CallerFromClaims() = %+v", caller)
	}
}

func TestGenerateTokenWithoutTenantYieldsDefaultBucketCaller(t *testing.T) {
	jm := newTestJWTManager()

	token, err := jm.GenerateToken("bob", "", "bob", nil)
	if err != nil {
		t.Fatalf("GenerateToken() error = %v", err)
	}
	claims, err := jm.ValidateToken(token)
	if err != nil {
		t.Fatalf("ValidateToken() error = %v", err)
	}
	if claims.TenantID != "" {
		t.Fatalf("claims.TenantID = %q, want empty", claims.TenantID)
	}
}

func TestRefreshTokenPreservesTenantID(t *testing.T) {
	jm := newTestJWTManager()

	token, err := jm.GenerateToken("alice", "acme", "alice", []string{"user"})
	if err != nil {
		t.Fatalf("GenerateToken() error = %v", err)
	}
	claims, err := jm.ValidateToken(token)
	if err != nil {
		t.Fatalf("ValidateToken() error = %v", err)
	}

	refreshed, err := jm.RefreshToken(claims)
	if err != nil {
		t.Fatalf("RefreshToken() error = %v", err)
	}
	refreshedClaims, err := jm.ValidateToken(refreshed)
	if err != nil {
		t.Fatalf("ValidateToken(refreshed) error = %v", err)
	}
	if refreshedClaims.TenantID != "acme" || refreshedClaims.UserID != "alice" {
		t.Fatalf("refreshed claims = %+v, want tenant acme for alice", refreshedClaims)
	}
}

func TestValidateTokenUsesStandardSubjectAndRequiresIdentity(t *testing.T) {
	jm := newTestJWTManager()
	expiry := jwt.NewNumericDate(time.Now().Add(time.Hour))

	// Every fixture here carries the mandatory realm claims; identity
	// resolution is what this test exercises, not token binding.
	realm := jwt.RegisteredClaims{
		Audience:  jwt.ClaimStrings{"data-fabric"},
		ExpiresAt: expiry,
		Issuer:    "data-fabric",
	}
	realmSubject := realm
	realmSubject.Subject = "alice"
	subjectToken, err := jwt.NewWithClaims(jwt.SigningMethodHS256, &Claims{
		RegisteredClaims: realmSubject,
	}).SignedString([]byte(jm.secretKey))
	if err != nil {
		t.Fatal(err)
	}
	claims, err := jm.ValidateToken(subjectToken)
	if err != nil {
		t.Fatalf("standard subject token rejected: %v", err)
	}
	if claims.UserID != "alice" {
		t.Fatalf("UserID = %q, want subject alice", claims.UserID)
	}

	for name, jwtClaims := range map[string]*Claims{
		"missing identity": {
			Username:         "alice",
			RegisteredClaims: realm,
		},
		"conflicting identity": {
			UserID: "alice",
			RegisteredClaims: func() jwt.RegisteredClaims {
				rc := realm
				rc.Subject = "bob"
				return rc
			}(),
		},
	} {
		t.Run(name, func(t *testing.T) {
			tokenString, err := jwt.NewWithClaims(jwt.SigningMethodHS256, jwtClaims).SignedString([]byte(jm.secretKey))
			if err != nil {
				t.Fatal(err)
			}
			if _, err := jm.ValidateToken(tokenString); err == nil {
				t.Fatal("token with invalid identity was accepted")
			}
		})
	}
}

// Tokens are bound to the realm that issued them: a token signed with the
// same shared secret but claiming another issuer or audience must not
// authorize the caller here (S1 security finding).

func TestGenerateTokenAndRefreshSetIssuerAndAudience(t *testing.T) {
	jm := newTestJWTManager()
	const wantIssuer, wantAudience = "data-fabric", "data-fabric"

	token, err := jm.GenerateToken("alice", "acme", "alice", nil)
	if err != nil {
		t.Fatalf("GenerateToken() error = %v", err)
	}
	claims, err := jm.ValidateToken(token)
	if err != nil {
		t.Fatalf("minted token rejected: %v", err)
	}
	if claims.Issuer != wantIssuer {
		t.Errorf("minted issuer = %q, want %q", claims.Issuer, wantIssuer)
	}
	if len(claims.Audience) != 1 || claims.Audience[0] != wantAudience {
		t.Errorf("minted audience = %v, want [%s]", claims.Audience, wantAudience)
	}

	refreshed, err := jm.RefreshToken(claims)
	if err != nil {
		t.Fatalf("RefreshToken() error = %v", err)
	}
	refreshedClaims, err := jm.ValidateToken(refreshed)
	if err != nil {
		t.Fatalf("refreshed token rejected: %v", err)
	}
	if refreshedClaims.Issuer != wantIssuer || len(refreshedClaims.Audience) != 1 || refreshedClaims.Audience[0] != wantAudience {
		t.Errorf("refreshed realm = %q/%v, want %q/[%s]", refreshedClaims.Issuer, refreshedClaims.Audience, wantIssuer, wantAudience)
	}
}

func TestValidateTokenRejectsForeignIssuerAndAudience(t *testing.T) {
	jm := newTestJWTManager()
	jm.requireRealm = true
	realmToken := func(mutate func(*jwt.RegisteredClaims)) string {
		t.Helper()
		rc := jwt.RegisteredClaims{
			Subject:   "alice",
			ExpiresAt: jwt.NewNumericDate(time.Now().Add(time.Hour)),
			Issuer:    "data-fabric",
			Audience:  jwt.ClaimStrings{"data-fabric"},
		}
		if mutate != nil {
			mutate(&rc)
		}
		token, err := jwt.NewWithClaims(jwt.SigningMethodHS256, &Claims{
			UserID:           "alice",
			RegisteredClaims: rc,
		}).SignedString([]byte(jm.secretKey))
		if err != nil {
			t.Fatal(err)
		}
		return token
	}

	if _, err := jm.ValidateToken(realmToken(nil)); err != nil {
		t.Fatalf("token for the local realm rejected: %v", err)
	}

	for name, mutate := range map[string]func(*jwt.RegisteredClaims){
		"foreign issuer":   func(rc *jwt.RegisteredClaims) { rc.Issuer = "other-gateway" },
		"missing issuer":   func(rc *jwt.RegisteredClaims) { rc.Issuer = "" },
		"foreign audience": func(rc *jwt.RegisteredClaims) { rc.Audience = jwt.ClaimStrings{"other-service"} },
		"missing audience": func(rc *jwt.RegisteredClaims) { rc.Audience = nil },
		"empty audience":   func(rc *jwt.RegisteredClaims) { rc.Audience = jwt.ClaimStrings{} },
	} {
		t.Run(name, func(t *testing.T) {
			token := realmToken(mutate)
			if _, err := jm.ValidateToken(token); err == nil {
				t.Fatalf("token with %s was accepted", name)
			}
		})
	}
}

func TestLegacyLocalJWTUpgradeAndStrictOptIn(t *testing.T) {
	jm := newTestJWTManager()
	legacy := &Claims{UserID: "alice", RegisteredClaims: jwt.RegisteredClaims{
		Issuer: tokenIssuer, Subject: "alice", ExpiresAt: jwt.NewNumericDate(time.Now().Add(time.Hour)),
	}}
	token, err := jwt.NewWithClaims(jwt.SigningMethodHS256, legacy).SignedString([]byte(jm.secretKey))
	if err != nil {
		t.Fatal(err)
	}
	claims, err := jm.ValidateToken(token)
	if err != nil {
		t.Fatalf("legacy token rejected by default: %v", err)
	}
	refreshed, err := jm.RefreshToken(claims)
	if err != nil {
		t.Fatal(err)
	}
	strict := NewJWTManager(jm.secretKey, time.Hour, true)
	if _, err := strict.ValidateToken(token); err == nil {
		t.Fatal("strict mode accepted legacy token without audience")
	}
	if _, err := strict.ValidateToken(refreshed); err != nil {
		t.Fatalf("strict mode rejected refreshed token: %v", err)
	}
}

func TestValidateTokenRequiresExpiration(t *testing.T) {
	jm := newTestJWTManager()
	token, err := jwt.NewWithClaims(jwt.SigningMethodHS256, &Claims{
		RegisteredClaims: jwt.RegisteredClaims{
			Subject:  "alice",
			Issuer:   "data-fabric",
			Audience: jwt.ClaimStrings{"data-fabric"},
		},
	}).SignedString([]byte(jm.secretKey))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := jm.ValidateToken(token); err == nil {
		t.Fatal("token without exp was accepted")
	}
}

func TestGenerateTokenRequiresUserID(t *testing.T) {
	if _, err := newTestJWTManager().GenerateToken("  ", "", "alice", nil); err == nil {
		t.Fatal("GenerateToken accepted an empty user ID")
	}
}

func TestExtractTokenFromHeaderAcceptsStandardBearerScheme(t *testing.T) {
	jm := newTestJWTManager()
	for _, header := range []string{"Bearer token", "bearer token", "BEARER   token"} {
		token, err := jm.ExtractTokenFromHeader(header)
		if err != nil || token != "token" {
			t.Errorf("ExtractTokenFromHeader(%q) = %q, %v; want token", header, token, err)
		}
	}
	for _, header := range []string{"Basic token", "Bearer", "Bearer token extra", " token"} {
		if _, err := jm.ExtractTokenFromHeader(header); err == nil {
			t.Errorf("ExtractTokenFromHeader(%q) unexpectedly succeeded", header)
		}
	}
}

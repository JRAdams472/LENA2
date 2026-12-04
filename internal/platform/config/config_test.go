package config

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// setRequiredEnv sets the minimum env vars needed for Load to succeed.
func setRequiredEnv(t *testing.T) {
	t.Helper()
	t.Setenv("LENA_DATABASE_URL", "postgres://user:pass@localhost:5432/db")
	t.Setenv("LENA_GOOGLE_CLIENT_ID", "client-id")
	t.Setenv("LENA_AUTH_AUDIENCES", "aud1,aud2")
}

func TestLoadDefaults(t *testing.T) {
	setRequiredEnv(t)

	cfg, err := Load()
	require.NoError(t, err)
	assert.Equal(t, "8080", cfg.Port)
	assert.Equal(t, "info", cfg.LogLevel)
	assert.Equal(t, "https://accounts.google.com", cfg.AuthIssuers)
	assert.Equal(t, "http://localhost", cfg.CORSAllowedOrigins)
	assert.Equal(t, "postgres://user:pass@localhost:5432/db", cfg.DatabaseURL)
	assert.Equal(t, "client-id", cfg.GoogleClientID)
	assert.Equal(t, "aud1,aud2", cfg.AuthAudiences)
	assert.Empty(t, cfg.AdminEmails)
	assert.Equal(t, "4M", cfg.GraphQLBodyLimit)
	assert.Equal(t, 5*time.Second, cfg.HTTPReadHeaderTimeout)
	assert.Equal(t, 15*time.Second, cfg.HTTPReadTimeout)
	assert.Equal(t, 130*time.Second, cfg.HTTPWriteTimeout)
	assert.Equal(t, 60*time.Second, cfg.HTTPIdleTimeout)
}

// TestLoadOptionalGoogleClientID asserts GOOGLE_CLIENT_ID is optional: it is
// only consumed by clients, not by server-side audience validation.
func TestLoadOptionalGoogleClientID(t *testing.T) {
	t.Setenv("LENA_DATABASE_URL", "postgres://user:pass@localhost:5432/db")
	t.Setenv("LENA_AUTH_AUDIENCES", "aud1")

	cfg, err := Load()
	require.NoError(t, err)
	assert.Empty(t, cfg.GoogleClientID)
}

func TestLoadOverrides(t *testing.T) {
	setRequiredEnv(t)
	t.Setenv("LENA_PORT", "9090")
	t.Setenv("LENA_LOG_LEVEL", "debug")
	t.Setenv("LENA_AUTH_ISSUERS", "https://issuer.example.com")
	t.Setenv("LENA_CORS_ALLOWED_ORIGINS", "https://app.example.com")
	t.Setenv("LENA_GRAPHQL_BODY_LIMIT", "128K")
	t.Setenv("LENA_HTTP_READ_TIMEOUT", "20s")

	cfg, err := Load()
	require.NoError(t, err)
	assert.Equal(t, "9090", cfg.Port)
	assert.Equal(t, "debug", cfg.LogLevel)
	assert.Equal(t, "https://issuer.example.com", cfg.AuthIssuers)
	assert.Equal(t, "https://app.example.com", cfg.CORSAllowedOrigins)
	assert.Equal(t, "128K", cfg.GraphQLBodyLimit)
	assert.Equal(t, 20*time.Second, cfg.HTTPReadTimeout)
}

func TestValidateServer(t *testing.T) {
	cases := []struct {
		name    string
		envVars map[string]string
		missing string
	}{
		{"missing all", map[string]string{}, "DATABASE_URL, AUTH_AUDIENCES"},
		{"missing database url", map[string]string{
			"LENA_AUTH_AUDIENCES": "aud",
		}, "DATABASE_URL"},
		{"missing auth audiences", map[string]string{
			"LENA_DATABASE_URL":     "postgres://x",
			"LENA_GOOGLE_CLIENT_ID": "id",
		}, "AUTH_AUDIENCES"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			for k, v := range tc.envVars {
				t.Setenv(k, v)
			}
			cfg, err := Load()
			require.NoError(t, err)
			require.NotNil(t, cfg)
			err = cfg.ValidateServer()
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.missing)
		})
	}
}

func TestValidateServer_SessionSecret(t *testing.T) {
	base := map[string]string{
		"LENA_DATABASE_URL":   "postgres://x",
		"LENA_AUTH_AUDIENCES": "aud",
	}
	cases := []struct {
		name    string
		secret  string
		wantErr bool
	}{
		{"unset is allowed", "", false},
		{"short secret rejected", "changeme", true},
		{"31 bytes rejected", "e2e-session-secret-not-for-prod", true},
		{"32 bytes accepted", "e2e-session-secret-not-for-prod!", false},
		{"generated secret accepted", "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			for k, v := range base {
				t.Setenv(k, v)
			}
			t.Setenv("LENA_SESSION_SECRET", tc.secret)
			cfg, err := Load()
			require.NoError(t, err)
			err = cfg.ValidateServer()
			if tc.wantErr {
				require.Error(t, err)
				assert.Contains(t, err.Error(), "SESSION_SECRET")
			} else {
				require.NoError(t, err)
			}
		})
	}
}

// TestValidateServer_TimeoutInvariants covers the two cross-field timeout
// rules: HTTP_WRITE_TIMEOUT must outlive GRAPHQL_AI_TIMEOUT or AI
// responses are killed mid-write, and IDEMPOTENCY_IN_FLIGHT_TTL must
// outlive it too or a retried mutation reclaims a live claim.
func TestValidateServer_TimeoutInvariants(t *testing.T) {
	base := map[string]string{
		"LENA_DATABASE_URL":   "postgres://x",
		"LENA_AUTH_AUDIENCES": "aud",
	}
	load := func(t *testing.T, env map[string]string) *Config {
		for k, v := range base {
			t.Setenv(k, v)
		}
		for k, v := range env {
			t.Setenv(k, v)
		}
		cfg, err := Load()
		require.NoError(t, err)
		return cfg
	}

	t.Run("defaults satisfy both invariants", func(t *testing.T) {
		require.NoError(t, load(t, nil).ValidateServer())
	})

	t.Run("write timeout must exceed AI timeout", func(t *testing.T) {
		cfg := load(t, map[string]string{"LENA_HTTP_WRITE_TIMEOUT": "30s"})
		err := cfg.ValidateServer()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "HTTP_WRITE_TIMEOUT")
	})

	t.Run("equal write and AI timeouts still fail", func(t *testing.T) {
		cfg := load(t, map[string]string{
			"LENA_HTTP_WRITE_TIMEOUT": "120s",
			"LENA_GRAPHQL_AI_TIMEOUT": "120s",
		})
		require.Error(t, cfg.ValidateServer())
	})

	t.Run("smaller AI timeout relaxes the bound", func(t *testing.T) {
		cfg := load(t, map[string]string{
			"LENA_HTTP_WRITE_TIMEOUT": "30s",
			"LENA_GRAPHQL_AI_TIMEOUT": "20s",
		})
		require.NoError(t, cfg.ValidateServer())
	})

	t.Run("in-flight TTL must exceed AI timeout", func(t *testing.T) {
		cfg := load(t, map[string]string{"LENA_IDEMPOTENCY_IN_FLIGHT_TTL": "60s"})
		err := cfg.ValidateServer()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "IDEMPOTENCY_IN_FLIGHT_TTL")
	})

	t.Run("in-flight invariant skipped when dedup disabled", func(t *testing.T) {
		cfg := load(t, map[string]string{
			"LENA_IDEMPOTENCY_IN_FLIGHT_TTL": "10s",
			"LENA_IDEMPOTENCY_ENABLED":       "false",
		})
		require.NoError(t, cfg.ValidateServer())
	})
}

func TestValidateServer_OCRFeatureFlags(t *testing.T) {
	base := map[string]string{
		"LENA_DATABASE_URL":   "postgres://x",
		"LENA_AUTH_AUDIENCES": "aud",
	}
	load := func(t *testing.T, extra map[string]string) *Config {
		t.Helper()
		for k, v := range base {
			t.Setenv(k, v)
		}
		for k, v := range extra {
			t.Setenv(k, v)
		}
		cfg, err := Load()
		require.NoError(t, err)
		return cfg
	}

	t.Run("ocr features default disabled without service urls", func(t *testing.T) {
		cfg := load(t, nil)
		assert.False(t, cfg.RecipeScanImportEnabled)
		assert.False(t, cfg.NutritionOCREnabled)
		assert.Empty(t, cfg.OCRServiceURL)
		require.NoError(t, cfg.ValidateServer())
	})

	t.Run("nutrition OCR requires explicit service url", func(t *testing.T) {
		cfg := load(t, map[string]string{"LENA_NUTRITION_OCR_ENABLED": "true"})
		err := cfg.ValidateServer()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "OCR_SERVICE_URL")
	})

	t.Run("recipe import requires OCR and extraction model urls", func(t *testing.T) {
		cfg := load(t, map[string]string{"LENA_RECIPE_SCAN_IMPORT_ENABLED": "true"})
		err := cfg.ValidateServer()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "OCR_SERVICE_URL")

		cfg = load(t, map[string]string{
			"LENA_RECIPE_SCAN_IMPORT_ENABLED": "true",
			"LENA_OCR_SERVICE_URL":            "http://ocr:8000",
		})
		err = cfg.ValidateServer()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "OLLAMA_URL")
	})

	t.Run("enabled OCR features accept explicit dependencies", func(t *testing.T) {
		cfg := load(t, map[string]string{
			"LENA_RECIPE_SCAN_IMPORT_ENABLED": "true",
			"LENA_NUTRITION_OCR_ENABLED":      "true",
			"LENA_OCR_SERVICE_URL":            "http://ocr:8000",
			"LENA_OLLAMA_URL":                 "http://ollama:11434",
		})
		require.NoError(t, cfg.ValidateServer())
	})
}

func TestValidateServer_Production(t *testing.T) {
	valid := map[string]string{
		"LENA_ENV":                     "production",
		"LENA_DATABASE_URL":            "postgres://x",
		"LENA_AUTH_AUDIENCES":          "real-google-client-id.apps.googleusercontent.com",
		"LENA_SESSION_SECRET":          "0123456789abcdef0123456789abcdef",
		"LENA_TRUSTED_PROXY_CIDRS":     "172.31.0.10/32",
		"LENA_CORS_ALLOWED_ORIGINS":    "https://lenaskitchen.app",
		"LENA_GRAPHQL_AI_TIMEOUT":      "20s",
		"LENA_HTTP_WRITE_TIMEOUT":      "30s",
		"LENA_IDEMPOTENCY_ENABLED":     "false",
		"LENA_GOOGLE_CLIENT_ID":        "real-google-client-id.apps.googleusercontent.com",
		"LENA_AUTH_ISSUERS":            "https://accounts.google.com",
		"LENA_REQUIRE_MEMBER_APPROVAL": "true",
	}
	load := func(t *testing.T, override map[string]string) *Config {
		t.Helper()
		for k, v := range valid {
			t.Setenv(k, v)
		}
		for k, v := range override {
			t.Setenv(k, v)
		}
		cfg, err := Load()
		require.NoError(t, err)
		return cfg
	}

	t.Run("valid production config passes", func(t *testing.T) {
		require.NoError(t, load(t, nil).ValidateServer())
	})

	t.Run("session secret is required", func(t *testing.T) {
		cfg := load(t, map[string]string{"LENA_SESSION_SECRET": ""})
		err := cfg.ValidateServer()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "SESSION_SECRET")
	})

	t.Run("trusted proxies are required", func(t *testing.T) {
		cfg := load(t, map[string]string{"LENA_TRUSTED_PROXY_CIDRS": ""})
		err := cfg.ValidateServer()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "TRUSTED_PROXY_CIDRS")
	})

	t.Run("invalid proxy cidr rejected", func(t *testing.T) {
		cfg := load(t, map[string]string{"LENA_TRUSTED_PROXY_CIDRS": "not-a-cidr"})
		err := cfg.ValidateServer()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "invalid CIDR")
	})

	t.Run("localhost cors rejected", func(t *testing.T) {
		cfg := load(t, map[string]string{"LENA_CORS_ALLOWED_ORIGINS": "http://localhost,http://localhost:3000"})
		err := cfg.ValidateServer()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "CORS_ALLOWED_ORIGINS")
	})

	t.Run("wildcard cors rejected", func(t *testing.T) {
		cfg := load(t, map[string]string{"LENA_CORS_ALLOWED_ORIGINS": "*"})
		err := cfg.ValidateServer()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "CORS_ALLOWED_ORIGINS")
	})

	t.Run("http cors rejected", func(t *testing.T) {
		cfg := load(t, map[string]string{"LENA_CORS_ALLOWED_ORIGINS": "http://lenaskitchen.app"})
		err := cfg.ValidateServer()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "absolute https")
	})

	t.Run("placeholder audience rejected", func(t *testing.T) {
		cfg := load(t, map[string]string{"LENA_AUTH_AUDIENCES": "your-google-client-id.apps.googleusercontent.com"})
		err := cfg.ValidateServer()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "placeholder")
	})

	t.Run("partial apple web configuration rejected", func(t *testing.T) {
		cfg := load(t, map[string]string{
			"LENA_APPLE_CLIENT_ID": "com.example.lena.web",
			"LENA_APPLE_TEAM_ID":   "TEAM123456",
		})
		err := cfg.ValidateServer()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "incomplete Apple web configuration")
		assert.Contains(t, err.Error(), "APPLE_KEY_ID")
		assert.Contains(t, err.Error(), "APPLE_PRIVATE_KEY_FILE")
		assert.Contains(t, err.Error(), "APPLE_REDIRECT_URI")
	})

	t.Run("complete apple web configuration passes", func(t *testing.T) {
		cfg := load(t, map[string]string{
			"LENA_APPLE_CLIENT_ID":        "com.example.lena.web",
			"LENA_APPLE_TEAM_ID":          "TEAM123456",
			"LENA_APPLE_KEY_ID":           "KEY1234567",
			"LENA_APPLE_PRIVATE_KEY_FILE": "/run/secrets/apple_signin_p8",
			"LENA_APPLE_REDIRECT_URI":     "https://lenaskitchen.app/auth/apple/callback",
		})
		require.NoError(t, cfg.ValidateServer())
	})

	t.Run("apple native bundle id alone remains valid", func(t *testing.T) {
		cfg := load(t, map[string]string{"LENA_APPLE_BUNDLE_ID": "com.example.lena"})
		require.NoError(t, cfg.ValidateServer())
	})

	t.Run("non https apple redirect rejected", func(t *testing.T) {
		cfg := load(t, map[string]string{
			"LENA_APPLE_CLIENT_ID":        "com.example.lena.web",
			"LENA_APPLE_TEAM_ID":          "TEAM123456",
			"LENA_APPLE_KEY_ID":           "KEY1234567",
			"LENA_APPLE_PRIVATE_KEY_FILE": "/run/secrets/apple_signin_p8",
			"LENA_APPLE_REDIRECT_URI":     "http://lenaskitchen.app/auth/apple/callback",
		})
		err := cfg.ValidateServer()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "APPLE_REDIRECT_URI")
	})
}

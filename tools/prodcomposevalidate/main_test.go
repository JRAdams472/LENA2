package main

import (
	"encoding/json"
	"strings"
	"testing"
)

func rawJSON(t *testing.T, value any) json.RawMessage {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func limits(memory string, cpus float64, pids int) deployConfig {
	var out deployConfig
	out.Resources.Limits.Memory = memory
	out.Resources.Limits.CPUs = cpus
	out.Resources.Limits.PIDs = pids
	return out
}

func validConfig(t *testing.T) composeConfig {
	t.Helper()
	appAttach := rawJSON(t, networkAttachment{IPv4Address: "172.31.1.10"})
	edgeAttach := rawJSON(t, networkAttachment{IPv4Address: "192.168.48.10", Aliases: []string{"lena2-caddy"}})
	emptyAttach := rawJSON(t, map[string]any{})

	service := func(networks map[string]json.RawMessage, deploy deployConfig) serviceConfig {
		return serviceConfig{
			Networks:    networks,
			Environment: map[string]string{},
			Deploy:      deploy,
		}
	}

	db := service(map[string]json.RawMessage{"default": emptyAttach}, limits("536870912", 0.5, 0))
	migrate := service(map[string]json.RawMessage{"default": emptyAttach}, deployConfig{})
	grant := service(map[string]json.RawMessage{"default": emptyAttach}, deployConfig{})
	hardened := func(svc serviceConfig) serviceConfig {
		svc.SecurityOpt = []string{"no-new-privileges:true"}
		svc.CapDrop = []string{"ALL"}
		svc.ReadOnly = true
		svc.Tmpfs = []string{"/tmp"}
		return svc
	}
	api := hardened(service(map[string]json.RawMessage{"default": emptyAttach, "app": emptyAttach}, limits("402653184", 0.75, 256)))
	web := hardened(service(map[string]json.RawMessage{"app": emptyAttach}, limits("268435456", 0.5, 256)))
	caddy := hardened(service(map[string]json.RawMessage{"app": appAttach, "edge": edgeAttach}, limits("67108864", 0.25, 0)))

	api.Image = "ghcr.io/jradams472/lena2-api:e9b6cd1"
	web.Image = "ghcr.io/jradams472/lena2-web:e9b6cd1"
	caddy.Expose = []json.RawMessage{rawJSON(t, "80")}
	caddy.CapAdd = []string{"NET_BIND_SERVICE"}
	caddy.Volumes = []volumeMount{{Type: "volume", Source: "caddy_data", Target: "/data"}, {Type: "volume", Source: "caddy_config", Target: "/config"}}
	caddy.Environment["LENA_OUTER_PROXY_CIDRS"] = "192.168.48.2/32"
	api.Environment = map[string]string{
		"LENA_ENV":                           "production",
		"LENA_TRUSTED_PROXY_CIDRS":           "172.31.1.10/32,192.168.48.2/32",
		"LENA_SESSION_SECRET":                "0123456789012345678901234567890123456789",
		"LENA_CORS_ALLOWED_ORIGINS":          "https://lenaskitchen.app",
		"LENA_GOOGLE_CLIENT_ID":              "google-client",
		"LENA_AUTH_AUDIENCES":                "google-client",
		"LENA_RECIPE_SCAN_IMPORT_ENABLED":    "false",
		"LENA_NUTRITION_OCR_ENABLED":         "false",
		"LENA_OCR_SERVICE_URL":               "",
		"LENA_OLLAMA_URL":                    "",
		"LENA_AI_PROVIDER":                   "",
		"LENA_DISCORD_CLIENT_ID":             "",
		"LENA_DISCORD_CLIENT_SECRET":         "",
		"LENA_MICROSOFT_CLIENT_ID":           "",
		"LENA_MICROSOFT_CLIENT_SECRET":       "",
		"LENA_FACEBOOK_CLIENT_ID":            "",
		"LENA_FACEBOOK_CLIENT_SECRET":        "",
		"LENA_APPLE_PRIVATE_KEY_FILE":        "",
		"LENA_INSTACART_API_KEY":             "",
		"LENA_REQUIRE_MEMBER_APPROVAL":       "true",
		"LENA_GRAPHQL_TIMEOUT":               "10s",
		"LENA_GRAPHQL_AI_TIMEOUT":            "120s",
		"LENA_HTTP_WRITE_TIMEOUT":            "130s",
		"LENA_AUTH_ISSUERS":                  "https://accounts.google.com",
		"LENA_APPLE_CLIENT_ID":               "",
		"LENA_APPLE_TEAM_ID":                 "",
		"LENA_APPLE_KEY_ID":                  "",
		"LENA_APPLE_BUNDLE_ID":               "",
		"LENA_IMPORT_INBOX":                  "/data/import/inbox",
		"LENA_DATABASE_URL":                  "postgres://example.invalid/lena",
		"LENA_PORT":                          "8080",
		"LENA_LOG_LEVEL":                     "info",
		"LENA_ADMIN_EMAILS":                  "",
		"LENA_PROTECTED_EMAILS":              "",
		"LENA_OLLAMA_MODEL":                  "qwen2.5:7b-instruct",
		"LENA_AI_MODEL":                      "",
		"LENA_AI_EMBED_MODEL":                "nomic-embed-text",
		"LENA_INSTACART_BASE_URL":            "https://connect.dev.instacart.tools",
		"LENA_INSTACART_TIMEOUT":             "15s",
		"LENA_DISCORD_REDIRECT_URI":          "http://localhost/auth/discord/callback",
		"LENA_DISCORD_MOBILE_REDIRECT_URI":   "",
		"LENA_MICROSOFT_TENANT":              "consumers",
		"LENA_MICROSOFT_REDIRECT_URI":        "http://localhost/auth/microsoft/callback",
		"LENA_MICROSOFT_MOBILE_REDIRECT_URI": "",
		"LENA_FACEBOOK_REDIRECT_URI":         "http://localhost/auth/facebook/callback",
		"LENA_FACEBOOK_MOBILE_REDIRECT_URI":  "",
	}

	return composeConfig{
		Services: map[string]serviceConfig{
			"db":         db,
			"db-migrate": migrate,
			"db-grant":   grant,
			"api":        api,
			"web":        web,
			"caddy":      caddy,
		},
		Networks: map[string]networkConfig{
			"app":     {},
			"default": {},
			"edge":    {Name: "lena2-edge", External: true},
		},
	}
}

func appSubnet(cfg *composeConfig, subnet string) {
	app := cfg.Networks["app"]
	app.IPAM.Config = append(app.IPAM.Config[:0], struct {
		Subnet string `json:"subnet"`
	}{Subnet: subnet})
	cfg.Networks["app"] = app
}

func requireErrorContaining(t *testing.T, errs []string, want string) {
	t.Helper()
	for _, err := range errs {
		if strings.Contains(err, want) {
			return
		}
	}
	t.Fatalf("validation errors did not contain %q:\n%s", want, strings.Join(errs, "\n"))
}

func TestValidProductionModelPasses(t *testing.T) {
	cfg := validConfig(t)
	appSubnet(&cfg, "172.31.1.0/24")
	if errs := validate(cfg); len(errs) != 0 {
		t.Fatalf("valid model failed validation:\n%s", strings.Join(errs, "\n"))
	}
}

func TestValidationCatchesProductionInvariantViolations(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(*composeConfig)
		want   string
	}{
		{
			name: "host port",
			mutate: func(cfg *composeConfig) {
				caddy := cfg.Services["caddy"]
				caddy.Ports = []json.RawMessage{rawJSON(t, map[string]any{"published": "80", "target": 80})}
				cfg.Services["caddy"] = caddy
			},
			want: "publishes host ports",
		},
		{
			name: "api joins edge",
			mutate: func(cfg *composeConfig) {
				api := cfg.Services["api"]
				api.Networks["edge"] = rawJSON(t, map[string]any{})
				cfg.Services["api"] = api
			},
			want: "joins lena2-edge",
		},
		{
			name: "mutable api image",
			mutate: func(cfg *composeConfig) {
				api := cfg.Services["api"]
				api.Image = "ghcr.io/jradams472/lena2-api:latest"
				cfg.Services["api"] = api
			},
			want: "immutable lowercase commit-sha tag or digest",
		},
		{
			name: "api build stanza",
			mutate: func(cfg *composeConfig) {
				api := cfg.Services["api"]
				api.Build = rawJSON(t, map[string]any{"context": "."})
				cfg.Services["api"] = api
			},
			want: "still has a build stanza",
		},
		{
			name: "missing memory cap",
			mutate: func(cfg *composeConfig) {
				api := cfg.Services["api"]
				api.Deploy.Resources.Limits.Memory = "0"
				cfg.Services["api"] = api
			},
			want: "memory limit",
		},
		{
			name: "broad caddy trusted proxy",
			mutate: func(cfg *composeConfig) {
				caddy := cfg.Services["caddy"]
				caddy.Environment["LENA_OUTER_PROXY_CIDRS"] = "192.168.48.0/24"
				cfg.Services["caddy"] = caddy
			},
			want: "not an exact host prefix",
		},
		{
			name: "private ranges trusted proxy",
			mutate: func(cfg *composeConfig) {
				caddy := cfg.Services["caddy"]
				caddy.Environment["LENA_OUTER_PROXY_CIDRS"] = "private_ranges"
				cfg.Services["caddy"] = caddy
			},
			want: "must not trust private_ranges",
		},
		{
			name: "api trust misses inner caddy",
			mutate: func(cfg *composeConfig) {
				api := cfg.Services["api"]
				api.Environment["LENA_TRUSTED_PROXY_CIDRS"] = "192.168.48.2/32"
				cfg.Services["api"] = api
			},
			want: "want exactly",
		},
		{
			name: "scan import enabled",
			mutate: func(cfg *composeConfig) {
				api := cfg.Services["api"]
				api.Environment["LENA_RECIPE_SCAN_IMPORT_ENABLED"] = "true"
				cfg.Services["api"] = api
			},
			want: "production must explicitly keep it false",
		},
		{
			name: "loopback cors",
			mutate: func(cfg *composeConfig) {
				api := cfg.Services["api"]
				api.Environment["LENA_CORS_ALLOWED_ORIGINS"] = "http://localhost"
				cfg.Services["api"] = api
			},
			want: "not https",
		},
		{
			name: "edge inherited ipam",
			mutate: func(cfg *composeConfig) {
				edge := cfg.Networks["edge"]
				edge.IPAM.Config = append(edge.IPAM.Config, struct {
					Subnet string `json:"subnet"`
				}{Subnet: "172.31.0.0/24"})
				cfg.Networks["edge"] = edge
			},
			want: "must not inherit compose-managed ipam",
		},
		{
			name: "missing caddy edge alias",
			mutate: func(cfg *composeConfig) {
				caddy := cfg.Services["caddy"]
				caddy.Networks["edge"] = rawJSON(t, networkAttachment{IPv4Address: "192.168.48.10"})
				cfg.Services["caddy"] = caddy
			},
			want: "must contain lena2-caddy",
		},
		{
			name: "api adds capability",
			mutate: func(cfg *composeConfig) {
				api := cfg.Services["api"]
				api.CapAdd = []string{"NET_ADMIN"}
				cfg.Services["api"] = api
			},
			want: "must not add Linux capabilities",
		},
		{
			name: "web root not read-only",
			mutate: func(cfg *composeConfig) {
				web := cfg.Services["web"]
				web.ReadOnly = false
				cfg.Services["web"] = web
			},
			want: "read-only root filesystem",
		},
		{
			name: "caddy missing writable config volume",
			mutate: func(cfg *composeConfig) {
				caddy := cfg.Services["caddy"]
				caddy.Volumes = []volumeMount{{Type: "volume", Source: "caddy_data", Target: "/data"}}
				cfg.Services["caddy"] = caddy
			},
			want: "writable /data and /config volumes",
		},
		{
			name: "unexpected optional service",
			mutate: func(cfg *composeConfig) {
				cfg.Services["ollama"] = serviceConfig{Networks: map[string]json.RawMessage{}, Environment: map[string]string{}}
			},
			want: "minimal production launch stack",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := validConfig(t)
			appSubnet(&cfg, "172.31.1.0/24")
			tt.mutate(&cfg)
			requireErrorContaining(t, validate(cfg), tt.want)
		})
	}
}

func TestImmutableImageReferenceAcceptsCommitTagsAndDigests(t *testing.T) {
	valid := []string{
		"ghcr.io/jradams472/lena2-api:e9b6cd1",
		"ghcr.io/jradams472/lena2-api:e9b6cd1aec9be1046cd9e01970cefa17f66e18f8",
		"ghcr.io/jradams472/lena2-api@sha256:003a97808e781aa9f7e75cc2f43d34d461099031faf5e20faefb9f61126836f0",
	}
	for _, ref := range valid {
		if err := immutableImageError(ref, "ghcr.io/jradams472/lena2-api"); err != nil {
			t.Errorf("%s should be valid: %v", ref, err)
		}
	}

	invalid := []string{
		"ghcr.io/jradams472/lena2-api:latest",
		"ghcr.io/jradams472/lena2-api:main",
		"ghcr.io/jradams472/lena2-api:v1.2.3",
		"ghcr.io/example/lena2-api:e9b6cd1",
		"ghcr.io/jradams472/lena2-api@sha256:abc",
	}
	for _, ref := range invalid {
		if err := immutableImageError(ref, "ghcr.io/jradams472/lena2-api"); err == nil {
			t.Errorf("%s should be invalid", ref)
		}
	}
}

func TestAppleSecretWiringRejectsSwarmOnlyOwnershipFields(t *testing.T) {
	cfg := validConfig(t)
	appSubnet(&cfg, "172.31.1.0/24")
	api := cfg.Services["api"]
	api.Environment["LENA_APPLE_PRIVATE_KEY_FILE"] = "/run/secrets/apple_signin_p8"
	api.Secrets = []secretMount{{Source: "apple_signin_p8", Target: "/run/secrets/apple_signin_p8", UID: "65532", GID: "65532", Mode: "0400"}}
	cfg.Services["api"] = api
	cfg.Secrets = map[string]secretConfig{"apple_signin_p8": {File: "/secure/AuthKey.p8"}}
	requireErrorContaining(t, validate(cfg), "ignores them outside Swarm")

	api.Secrets[0].UID = ""
	api.Secrets[0].GID = ""
	api.Secrets[0].Mode = ""
	cfg.Services["api"] = api
	if errs := validate(cfg); len(errs) != 0 {
		t.Fatalf("valid Apple secret wiring failed validation:\n%s", strings.Join(errs, "\n"))
	}
}

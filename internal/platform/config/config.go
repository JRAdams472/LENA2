// Package config provides platform plumbing for the LENA2 service.
package config

import (
	"fmt"
	"net"
	"net/url"
	"strings"
	"time"

	"github.com/kelseyhightower/envconfig"
)

// Config holds all runtime configuration for the LENA2 application.
type Config struct {
	Port     string `envconfig:"PORT" default:"8080"`
	LogLevel string `envconfig:"LOG_LEVEL" default:"info"`
	// Environment selects deployment-mode invariants. Production enables
	// fail-closed validation for sessions, proxy trust, CORS, and auth
	// placeholder values.
	Environment string `envconfig:"ENV" default:"development"`
	DatabaseURL string `envconfig:"DATABASE_URL"`
	// GoogleClientID is the Google OAuth client ID handed to clients (e.g.
	// NEXT_PUBLIC_GOOGLE_CLIENT_ID); it is not used for server-side
	// audience validation, so it is optional here.
	GoogleClientID string `envconfig:"GOOGLE_CLIENT_ID" default:""`
	// AdminEmails is a comma-separated bootstrap list of emails promoted to
	// the 'admin' role on their next authenticated request.
	AdminEmails string `envconfig:"ADMIN_EMAILS" default:""`
	// ProtectedEmails is a comma-separated list of admin emails that can
	// never be demoted or deactivated (banned) — the escape hatch that
	// keeps an owner from being locked out of their own deployment.
	ProtectedEmails string `envconfig:"PROTECTED_EMAILS" default:""`
	// RequireMemberApproval gates first-time sign-ins behind admin review
	// (LEN-127): a new account stays 'pending' — and gets no household or
	// app data — until an admin approves it. Defaults to true; e2e and dev
	// stacks set it false to preserve the old auto-admit behavior.
	RequireMemberApproval bool   `envconfig:"REQUIRE_MEMBER_APPROVAL" default:"true"`
	AuthIssuers           string `envconfig:"AUTH_ISSUERS" default:"https://accounts.google.com"`
	// TrustedProxyCIDRs is a comma-separated list of trusted proxy CIDRs
	// for X-Forwarded-For parsing. Leave empty to trust loopback only.
	TrustedProxyCIDRs  string `envconfig:"TRUSTED_PROXY_CIDRS" default:""`
	AuthAudiences      string `envconfig:"AUTH_AUDIENCES"`
	CORSAllowedOrigins string `envconfig:"CORS_ALLOWED_ORIGINS" default:"http://localhost"`
	// ServiceName is the OpenTelemetry service.name resource attribute.
	ServiceName string `envconfig:"OTEL_SERVICE_NAME" default:"lena2"`
	// OTLPEndpoint is the OTLP gRPC collector endpoint for traces; empty
	// disables trace export while metrics remain available on /metrics.
	OTLPEndpoint string `envconfig:"OTEL_EXPORTER_OTLP_ENDPOINT" default:""`
	// OTLPInsecure disables TLS on the OTLP gRPC exporter. Defaults to true
	// to preserve existing behaviour (collector on the private compose
	// network); set false when exporting to a TLS-enabled collector.
	OTLPInsecure bool `envconfig:"OTEL_EXPORTER_OTLP_INSECURE" default:"true"`
	// GraphQL hardening knobs: maximum query depth, maximum raw query
	// length in bytes, and per-user request rate limiting.
	GraphQLMaxDepth           int `envconfig:"GRAPHQL_MAX_DEPTH" default:"15"`
	GraphQLMaxQueryLength     int `envconfig:"GRAPHQL_MAX_QUERY_LENGTH" default:"8192"`
	GraphQLRateLimitPerMinute int `envconfig:"GRAPHQL_RATE_LIMIT_PER_MINUTE" default:"120"`
	GraphQLRateLimitBurst     int `envconfig:"GRAPHQL_RATE_LIMIT_BURST" default:"20"`
	// IP-keyed limiting applied before authentication so unauthenticated
	// traffic (including JWKS-refresh amplification) is throttled. Looser
	// than the per-user limit because one IP can front several users.
	IPRateLimitPerMinute int `envconfig:"IP_RATE_LIMIT_PER_MINUTE" default:"300"`
	IPRateLimitBurst     int `envconfig:"IP_RATE_LIMIT_BURST" default:"60"`
	// AuthCodeExchangeRateLimit is a single global bucket bounding
	// /auth/session/{provider} code-exchange calls — each attempt makes an
	// outbound request to the provider's token endpoint, so the cap must
	// hold even when the flood is spread across many source IPs.
	AuthCodeExchangeRateLimitPerMinute int `envconfig:"AUTH_CODE_EXCHANGE_RATE_LIMIT_PER_MINUTE" default:"60"`
	AuthCodeExchangeRateLimitBurst     int `envconfig:"AUTH_CODE_EXCHANGE_RATE_LIMIT_BURST" default:"20"`
	// GraphQLBodyLimit caps the HTTP request body accepted by /graphql
	// (echo BodyLimit syntax, e.g. "64K"). The query-length limit above
	// applies to the query string inside the body, this applies to the
	// whole payload before it is read.
	GraphQLBodyLimit string `envconfig:"GRAPHQL_BODY_LIMIT" default:"4M"`
	// GraphQLTimeout bounds each GraphQL execution; resolvers outliving a
	// disconnected client are cancelled and reported as TIMEOUT.
	GraphQLTimeout time.Duration `envconfig:"GRAPHQL_TIMEOUT" default:"10s"`
	// GraphQLAITimeout replaces GraphQLTimeout for operations whose root
	// fields call the LLM provider (askAssistant, suggestMeals,
	// suggestEventFixes, suggestPairings, suggestCocktails). Real models
	// cannot answer inside the snappy-interactive budget; keep
	// GraphQLTimeout tight and give only AI traffic the longer leash.
	// Note: HTTPWriteTimeout must exceed this for the response to reach
	// the client, and the provider-side AI_TIMEOUT still caps each call.
	GraphQLAITimeout time.Duration `envconfig:"GRAPHQL_AI_TIMEOUT" default:"120s"`
	// GraphQLMaxCost bounds the number of field resolutions a single
	// request may perform; depth/length limits alone do not bound
	// cardinality of wide list queries. The floor is set by the
	// unpaginated catalog lists (brands/ingredients): a seeded catalog
	// page resolves ~65k fields, so 100k still rejects pathological
	// nested queries without breaking legitimate pages.
	GraphQLMaxCost int `envconfig:"GRAPHQL_MAX_COST" default:"100000"`
	// GraphQLDisableIntrospection turns off schema introspection entirely.
	// When false, introspection is still restricted to admin role members;
	// this switch exists for deployments that want no introspection at all.
	GraphQLDisableIntrospection bool `envconfig:"GRAPHQL_DISABLE_INTROSPECTION" default:"false"`
	// DatabaseStatementTimeout is the PostgreSQL statement_timeout applied
	// to every pooled connection so queries abandoned by a cancelled
	// request still die server-side. It should exceed GraphQLTimeout so
	// the deadline hits the resolver context first.
	DatabaseStatementTimeout time.Duration `envconfig:"DATABASE_STATEMENT_TIMEOUT" default:"15s"`
	// HTTP server timeouts. Without them the server is exposed to
	// slowloris-style connection exhaustion. HTTPWriteTimeout must exceed
	// GraphQLAITimeout or AI requests are killed mid-response before the
	// 120s budget is reached; ValidateServer enforces that invariant.
	HTTPReadHeaderTimeout time.Duration `envconfig:"HTTP_READ_HEADER_TIMEOUT" default:"5s"`
	HTTPReadTimeout       time.Duration `envconfig:"HTTP_READ_TIMEOUT" default:"15s"`
	HTTPWriteTimeout      time.Duration `envconfig:"HTTP_WRITE_TIMEOUT" default:"130s"`
	HTTPIdleTimeout       time.Duration `envconfig:"HTTP_IDLE_TIMEOUT" default:"60s"`
	// OCRServiceURL is the base URL of the OCR microservice. Empty disables
	// OCR clients; enabling either OCR feature below requires an explicit URL.
	OCRServiceURL string `envconfig:"OCR_SERVICE_URL" default:""`
	// OCRTimeout caps the call to the OCR service.
	OCRTimeout time.Duration `envconfig:"OCR_TIMEOUT" default:"20s"`
	// RecipeScanImportEnabled enables admin recipe-scan uploads and the
	// import processing pipeline. It is intentionally opt-in because the
	// pipeline requires the OCR sidecar and a server-side extraction model.
	RecipeScanImportEnabled bool `envconfig:"RECIPE_SCAN_IMPORT_ENABLED" default:"false"`
	// NutritionOCREnabled enables nutrition-label photo OCR. It is
	// intentionally opt-in because every submission invokes the OCR sidecar.
	NutritionOCREnabled bool `envconfig:"NUTRITION_OCR_ENABLED" default:"false"`
	// InstacartAPIKey authenticates products_link calls to the Instacart
	// Developer Platform. Empty disables the shopping integration:
	// shopperProviders returns an empty list and createShoppingLink
	// reports UNAVAILABLE.
	InstacartAPIKey string `envconfig:"INSTACART_API_KEY" default:""`
	// InstacartBaseURL selects the IDP server — connect.dev.instacart.tools
	// for development keys, connect.instacart.com for production keys.
	InstacartBaseURL string `envconfig:"INSTACART_BASE_URL" default:"https://connect.dev.instacart.tools"`
	// InstacartTimeout caps one products_link call.
	InstacartTimeout time.Duration `envconfig:"INSTACART_TIMEOUT" default:"15s"`
	// NutritionPhotoMaxBytes is the maximum decoded image size accepted by
	// submitItemNutritionPhoto.
	NutritionPhotoMaxBytes int `envconfig:"NUTRITION_PHOTO_MAX_BYTES" default:"6291456"`
	// RecipeScanMaxBytes is the maximum decoded recipe scan (image or PDF)
	// accepted by submitRecipeScan.
	RecipeScanMaxBytes int `envconfig:"RECIPE_SCAN_MAX_BYTES" default:"20971520"`
	// RecipeImportHouseholdActiveMax caps how many non-terminal recipe-scan
	// imports one household can hold at once; approving or rejecting an
	// import frees a slot.
	RecipeImportHouseholdActiveMax int `envconfig:"RECIPE_IMPORT_HOUSEHOLD_ACTIVE_MAX" default:"5"`
	// OllamaURL is the base URL of the local Ollama API. Empty disables the
	// recipe OCR import feature entirely.
	OllamaURL string `envconfig:"OLLAMA_URL" default:""`
	// OllamaModel is the model used for structured recipe extraction.
	OllamaModel string `envconfig:"OLLAMA_MODEL" default:"qwen2.5:7b-instruct"`
	// OllamaTemperature is the sampling temperature for extraction. Keep it
	// low (0.0-0.2) because the task is extraction, not generation.
	OllamaTemperature float64 `envconfig:"OLLAMA_TEMPERATURE" default:"0.1"`
	// OllamaNumCtx is the context window size in tokens.
	OllamaNumCtx int `envconfig:"OLLAMA_NUM_CTX" default:"8192"`
	// OllamaVisionModel is an optional vision model that can be used instead
	// of the OCR + extraction pipeline. Empty means the vision path is not
	// used.
	OllamaVisionModel string `envconfig:"OLLAMA_VISION_MODEL" default:""`
	// AIProvider selects the assistant LLM backend: "ollama" or "mock".
	// Empty disables all AI assistant features.
	AIProvider string `envconfig:"AI_PROVIDER" default:""`
	// AIModel overrides the model used for assistant calls; empty falls
	// back to OllamaModel.
	AIModel string `envconfig:"AI_MODEL" default:""`
	// AITemperature is the sampling temperature for assistant generation.
	// Slightly higher than extraction because suggestions benefit from a
	// little creativity.
	AITemperature float64 `envconfig:"AI_TEMPERATURE" default:"0.2"`
	// AINumCtx is the assistant context window in tokens.
	AINumCtx int `envconfig:"AI_NUM_CTX" default:"8192"`
	// AITimeout caps a single assistant provider call.
	AITimeout time.Duration `envconfig:"AI_TIMEOUT" default:"60s"`
	// AIMaxToolRounds bounds how many tool-call round trips one assistant
	// request may take before the loop gives up.
	AIMaxToolRounds int `envconfig:"AI_MAX_TOOL_ROUNDS" default:"5"`
	// AIEmbedModel is the Ollama embedding model for semantic recipe search.
	// The schema column is vector(768), so the model must produce 768-dim
	// vectors (nomic-embed-text does).
	AIEmbedModel string `envconfig:"AI_EMBED_MODEL" default:"nomic-embed-text"`
	// AIEmbedTimeout caps one embedding call.
	AIEmbedTimeout time.Duration `envconfig:"AI_EMBED_TIMEOUT" default:"30s"`
	// SessionSecret signs LENA-issued access tokens (HS256) for the
	// refresh-token session flow. Empty disables session issuing — OIDC-only
	// mode, matching the pre-session behaviour.
	SessionSecret string `envconfig:"SESSION_SECRET" default:""`
	// SessionAccessTTL is the access-token lifetime; clients refresh on
	// expiry rather than re-signing in.
	SessionAccessTTL time.Duration `envconfig:"SESSION_ACCESS_TTL" default:"15m"`
	// SessionRefreshTTL is the sliding refresh-token lifetime; each
	// successful rotation extends it.
	SessionRefreshTTL time.Duration `envconfig:"SESSION_REFRESH_TTL" default:"720h"`
	// DiscordClientID/Secret configure Discord OAuth2 sign-in. Empty
	// disables the provider — /auth/session/discord and discord link
	// requests return 503. The secret never leaves the server: the
	// authorization-code exchange happens here, not in clients.
	DiscordClientID     string `envconfig:"DISCORD_CLIENT_ID" default:""`
	DiscordClientSecret string `envconfig:"DISCORD_CLIENT_SECRET" default:""`
	// DiscordRedirectURI must exactly match a redirect registered in the
	// Discord app (e.g. http://localhost/auth/discord/callback); it is
	// echoed in the token exchange.
	DiscordRedirectURI string `envconfig:"DISCORD_REDIRECT_URI" default:""`
	// DiscordMobileRedirectURI is the deep-link URI the mobile app uses
	// for its authorize request (e.g. lena://oauth/discord). When set it
	// joins the allowlist of redirect URIs the code exchange echoes.
	DiscordMobileRedirectURI string `envconfig:"DISCORD_MOBILE_REDIRECT_URI" default:""`
	// MicrosoftClientID/Secret configure Microsoft Entra sign-in via the
	// authorization-code exchange (the token response carries an OIDC
	// id_token). MicrosoftTenant scopes sign-in: "consumers" (personal
	// accounts, the default) or a tenant GUID for one organization;
	// "common"/"organizations" are unsupported because their issuer is
	// templated per tenant.
	MicrosoftClientID     string `envconfig:"MICROSOFT_CLIENT_ID" default:""`
	MicrosoftClientSecret string `envconfig:"MICROSOFT_CLIENT_SECRET" default:""`
	MicrosoftTenant       string `envconfig:"MICROSOFT_TENANT" default:"consumers"`
	MicrosoftRedirectURI  string `envconfig:"MICROSOFT_REDIRECT_URI" default:""`
	// MicrosoftMobileRedirectURI is the app's deep-link redirect — see
	// DiscordMobileRedirectURI.
	MicrosoftMobileRedirectURI string `envconfig:"MICROSOFT_MOBILE_REDIRECT_URI" default:""`
	// FacebookClientID/Secret configure Facebook Login (OIDC id_token via
	// the authorization-code exchange). The redirect URI must match a
	// redirect registered in the Facebook app; id_tokens require the
	// nonce sent in the authorize request.
	FacebookClientID     string `envconfig:"FACEBOOK_CLIENT_ID" default:""`
	FacebookClientSecret string `envconfig:"FACEBOOK_CLIENT_SECRET" default:""`
	FacebookRedirectURI  string `envconfig:"FACEBOOK_REDIRECT_URI" default:""`
	// FacebookMobileRedirectURI is the app's deep-link redirect — see
	// DiscordMobileRedirectURI.
	FacebookMobileRedirectURI string `envconfig:"FACEBOOK_MOBILE_REDIRECT_URI" default:""`
	// AppleClientID is the Sign in with Apple Services ID used by the web
	// authorization-code exchange — also the audience on web id_tokens.
	// The client_secret Apple requires is not static: the server mints a
	// short-lived ES256 JWT per exchange, signed with the .p8 key in
	// ApplePrivateKeyFile, so AppleTeamID/AppleKeyID identify the signing
	// identity. Empty disables the provider entirely.
	AppleClientID    string `envconfig:"APPLE_CLIENT_ID" default:""`
	AppleRedirectURI string `envconfig:"APPLE_REDIRECT_URI" default:""`
	AppleTeamID      string `envconfig:"APPLE_TEAM_ID" default:""`
	AppleKeyID       string `envconfig:"APPLE_KEY_ID" default:""`
	// ApplePrivateKeyFile is the path to the .p8 PEM (ECDSA P-256) key
	// downloaded from the Apple developer account; mounted as a secret,
	// never committed — same convention as FCM_CREDENTIALS_FILE.
	ApplePrivateKeyFile string `envconfig:"APPLE_PRIVATE_KEY_FILE" default:""`
	// AppleBundleID is the iOS bundle identifier. Set it to trust
	// appleid.apple.com tokens issued to the native app — the mobile
	// Sign in with Apple sheet returns an id_token that authenticates
	// directly as a bearer credential.
	AppleBundleID string `envconfig:"APPLE_BUNDLE_ID" default:""`
	// ImportInbox is the directory where source images/PDFs are placed before
	// the importer processes them. The new submitRecipeScan mutation also
	// writes uploaded admin scans here.
	ImportInbox string `envconfig:"IMPORT_INBOX" default:"./import/inbox"`
	// ImportAutoAcceptConfidence is the fuzzy-match score (0.0-1.0) at which
	// an OCR'd ingredient is automatically mapped to a catalog item.
	ImportAutoAcceptConfidence float64 `envconfig:"IMPORT_AUTO_ACCEPT_CONFIDENCE" default:"0.92"`
	// ImportReviewThreshold is the minimum fuzzy-match score that will be
	// shown to the admin for manual review. Anything below this is considered
	// unmatched.
	ImportReviewThreshold float64 `envconfig:"IMPORT_REVIEW_THRESHOLD" default:"0.75"`
	// ImportWorkerConcurrency controls how many recipe imports are processed
	// in parallel. Defaults to 1 to avoid GPU contention.
	ImportWorkerConcurrency int `envconfig:"IMPORT_WORKER_CONCURRENCY" default:"1"`
	// ImportStageTimeout caps each pipeline stage (OCR, draft, mapping) so a
	// stuck worker cannot hold a job forever.
	ImportStageTimeout time.Duration `envconfig:"IMPORT_STAGE_TIMEOUT" default:"2m"`
	// OCRConfidenceThreshold is the minimum per-word confidence (0-100) the
	// importer will accept before flagging a page for re-scan.
	OCRConfidenceThreshold int `envconfig:"OCR_CONFIDENCE_THRESHOLD" default:"50"`
	// ProfanityExtraTerms is a comma-separated list of additional English
	// terms the profanity detector should flag beyond the built-in deny-list.
	ProfanityExtraTerms string `envconfig:"PROFANITY_EXTRA_TERMS" default:""`
	// IdempotencyEnabled turns on mutation dedup: Idempotency-Key replays
	// and the byte-identical payload fallback.
	IdempotencyEnabled bool `envconfig:"IDEMPOTENCY_ENABLED" default:"true"`
	// IdempotencyKeyTTL bounds how long a completed mutation response is
	// kept for replay under an explicit Idempotency-Key.
	IdempotencyKeyTTL time.Duration `envconfig:"IDEMPOTENCY_KEY_TTL" default:"24h"`
	// IdempotencyAutoTTL is the fallback dedup window for byte-identical
	// mutation payloads that arrive without a key.
	IdempotencyAutoTTL time.Duration `envconfig:"IDEMPOTENCY_AUTO_TTL" default:"30s"`
	// IdempotencyInFlightTTL bounds how long a claimed-but-unfinished
	// request may hold its key before a duplicate reclaims it. It must
	// exceed GraphQLAITimeout or a retried mutation can reclaim a live
	// claim and execute twice; ValidateServer enforces that invariant.
	IdempotencyInFlightTTL time.Duration `envconfig:"IDEMPOTENCY_IN_FLIGHT_TTL" default:"150s"`
	// IdempotencyWaitTimeout bounds how long a duplicate waits on an
	// in-flight twin before returning IDEMPOTENCY_IN_FLIGHT.
	IdempotencyWaitTimeout time.Duration `envconfig:"IDEMPOTENCY_WAIT_TIMEOUT" default:"30s"`
	// NotificationSweepInterval is how often the reminder sweep runs; the
	// sweep itself is cheap (three indexed queries) so an hourly cadence
	// keeps reminders timely without waking the DB constantly.
	NotificationSweepInterval time.Duration `envconfig:"NOTIFY_SWEEP_INTERVAL" default:"1h"`
	// NotificationHour is the server-local hour reminders become due; meals
	// are date-granular so "N days before" pins to this hour.
	NotificationHour int `envconfig:"NOTIFY_HOUR" default:"8"`
	// NotificationExpiryDays is how far ahead of userprefs.household_item
	// expires_at the expiry reminder fires.
	NotificationExpiryDays int `envconfig:"NOTIFY_EXPIRY_DAYS" default:"3"`
	// PushProvider selects the push sender: "log" records would-be sends
	// (default — dev and e2e exercise the full pipeline without Firebase
	// credentials), "fcm" calls Firebase Cloud Messaging.
	PushProvider string `envconfig:"PUSH_PROVIDER" default:"log"`
	// PushPollInterval is how often the delivery worker drains
	// household.push_delivery.
	PushPollInterval time.Duration `envconfig:"PUSH_POLL_INTERVAL" default:"5s"`
	// PushMaxAttempts bounds delivery retries before a row is failed.
	PushMaxAttempts int32 `envconfig:"PUSH_MAX_ATTEMPTS" default:"5"`
	// FCMCredentialsFile is the service-account JSON path used when
	// PUSH_PROVIDER=fcm; mounted as a secret, never committed.
	FCMCredentialsFile string `envconfig:"FCM_CREDENTIALS_FILE" default:""`
	// AnalyticsDecayInterval is how often analytics.selection_score is
	// rebuilt from the interaction-event log.
	AnalyticsDecayInterval time.Duration `envconfig:"ANALYTICS_DECAY_INTERVAL" default:"6h"`
	// AnalyticsHalfLifeDays is the engagement half-life in days — an event
	// contributes half its weight after this long.
	AnalyticsHalfLifeDays float64 `envconfig:"ANALYTICS_HALF_LIFE_DAYS" default:"90"`
}

// Load reads configuration from environment variables.
func Load() (*Config, error) {
	var cfg Config
	if err := envconfig.Process("lena", &cfg); err != nil {
		return nil, fmt.Errorf("failed to load config: %w", err)
	}
	return &cfg, nil
}

// ValidateServer checks the fields required by the LENA2 API server.
// The ocrimport CLI reuses Load but does not need these values.
func (c *Config) ValidateServer() error {
	var missing []string
	if c.DatabaseURL == "" {
		missing = append(missing, "DATABASE_URL")
	}
	// A configured code-exchange OIDC provider supplies its own audience
	// (client id), so AUTH_AUDIENCES can be empty only in that case.
	if c.AuthAudiences == "" && c.MicrosoftClientID == "" && c.FacebookClientID == "" &&
		c.AppleClientID == "" && c.AppleBundleID == "" {
		missing = append(missing, "AUTH_AUDIENCES")
	}
	if len(missing) > 0 {
		return fmt.Errorf("missing required server configuration: %s", strings.Join(missing, ", "))
	}

	if strings.Contains(c.AuthAudiences, "dummy") && !strings.Contains(c.AuthIssuers, "testissuer") {
		return fmt.Errorf("AUTH_AUDIENCES contains the placeholder value 'dummy'; set a real audience or configure a test issuer")
	}

	switch strings.ToLower(strings.TrimSpace(c.Environment)) {
	case "development", "test", "production":
	default:
		return fmt.Errorf("ENV must be one of development, test, or production")
	}

	if c.RecipeScanImportEnabled {
		if strings.TrimSpace(c.OCRServiceURL) == "" {
			return fmt.Errorf("OCR_SERVICE_URL is required when RECIPE_SCAN_IMPORT_ENABLED=true")
		}
		if strings.TrimSpace(c.OllamaURL) == "" {
			return fmt.Errorf("OLLAMA_URL is required when RECIPE_SCAN_IMPORT_ENABLED=true")
		}
	}
	if c.NutritionOCREnabled && strings.TrimSpace(c.OCRServiceURL) == "" {
		return fmt.Errorf("OCR_SERVICE_URL is required when NUTRITION_OCR_ENABLED=true")
	}

	for _, cidr := range splitCSV(c.TrustedProxyCIDRs) {
		if _, _, err := net.ParseCIDR(cidr); err != nil {
			return fmt.Errorf("TRUSTED_PROXY_CIDRS contains invalid CIDR %q", cidr)
		}
	}

	if strings.EqualFold(strings.TrimSpace(c.Environment), "production") {
		if err := c.validateProduction(); err != nil {
			return err
		}
	}

	// A weak HS256 key can be brute-forced offline from a single captured
	// access token, so anything under 32 bytes refuses to boot.
	if c.SessionSecret != "" && len(c.SessionSecret) < 32 {
		return fmt.Errorf("SESSION_SECRET must be at least 32 bytes when set; generate one with 'openssl rand -base64 48'")
	}

	// Timeout invariants: a response must be able to outlive the longest
	// GraphQL execution, and an idempotency claim must not be reclaimable
	// while the mutation holding it could still be running.
	if c.HTTPWriteTimeout <= c.GraphQLAITimeout {
		return fmt.Errorf("HTTP_WRITE_TIMEOUT (%s) must exceed GRAPHQL_AI_TIMEOUT (%s) or AI requests are killed mid-response", c.HTTPWriteTimeout, c.GraphQLAITimeout)
	}
	if c.IdempotencyEnabled && c.IdempotencyInFlightTTL <= c.GraphQLAITimeout {
		return fmt.Errorf("IDEMPOTENCY_IN_FLIGHT_TTL (%s) must exceed GRAPHQL_AI_TIMEOUT (%s) or a retried mutation can reclaim a live claim", c.IdempotencyInFlightTTL, c.GraphQLAITimeout)
	}

	return nil
}

// validateProduction enforces the deployment invariants that are too strict
// for local development but required before real household data is exposed.
func (c *Config) validateProduction() error {
	if c.SessionSecret == "" {
		return fmt.Errorf("SESSION_SECRET is required in production; generate one with 'openssl rand -base64 48'")
	}
	if len(splitCSV(c.TrustedProxyCIDRs)) == 0 {
		return fmt.Errorf("TRUSTED_PROXY_CIDRS is required in production and must name only the deployed proxy addresses")
	}
	origins := splitCSV(c.CORSAllowedOrigins)
	if len(origins) == 0 {
		return fmt.Errorf("CORS_ALLOWED_ORIGINS is required in production; use the deployed HTTPS origin rather than localhost")
	}
	for _, origin := range origins {
		if origin == "*" {
			return fmt.Errorf("CORS_ALLOWED_ORIGINS must not use '*' in production")
		}
		u, err := url.Parse(origin)
		if err != nil || u.Scheme != "https" || u.Host == "" {
			return fmt.Errorf("CORS_ALLOWED_ORIGINS entry %q must be an absolute https origin in production", origin)
		}
		host := strings.ToLower(u.Hostname())
		if host == "localhost" || host == "127.0.0.1" || host == "::1" {
			return fmt.Errorf("CORS_ALLOWED_ORIGINS must not use localhost in production")
		}
	}
	placeholderValues := []string{
		c.GoogleClientID,
		c.AuthIssuers,
		c.AuthAudiences,
		c.DiscordClientID,
		c.MicrosoftClientID,
		c.FacebookClientID,
		c.AppleClientID,
	}
	for _, value := range placeholderValues {
		if hasConfigPlaceholder(value) {
			return fmt.Errorf("production OAuth configuration contains a placeholder value; set real issuer, audience, and client IDs")
		}
	}

	// Apple web sign-in is all-or-nothing in production: a partially
	// configured provider otherwise degrades to a missing button or a 503
	// only after deploy. APPLE_BUNDLE_ID is deliberately outside this set —
	// native-only Apple sign-in is a valid configuration.
	appleWeb := []struct {
		name  string
		value string
	}{
		{"APPLE_CLIENT_ID", c.AppleClientID},
		{"APPLE_TEAM_ID", c.AppleTeamID},
		{"APPLE_KEY_ID", c.AppleKeyID},
		{"APPLE_PRIVATE_KEY_FILE", c.ApplePrivateKeyFile},
		{"APPLE_REDIRECT_URI", c.AppleRedirectURI},
	}
	configured := 0
	for _, field := range appleWeb {
		if strings.TrimSpace(field.value) != "" {
			configured++
		}
	}
	if configured > 0 && configured < len(appleWeb) {
		missing := make([]string, 0, len(appleWeb))
		for _, field := range appleWeb {
			if strings.TrimSpace(field.value) == "" {
				missing = append(missing, field.name)
			}
		}
		return fmt.Errorf("incomplete Apple web configuration in production; missing %s", strings.Join(missing, ", "))
	}
	if configured == len(appleWeb) {
		u, err := url.Parse(c.AppleRedirectURI)
		if err != nil || u.Scheme != "https" || u.Host == "" {
			return fmt.Errorf("APPLE_REDIRECT_URI must be an absolute https URL in production")
		}
	}
	return nil
}

func splitCSV(s string) []string {
	parts := strings.Split(s, ",")
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		if trimmed := strings.TrimSpace(part); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

func hasConfigPlaceholder(value string) bool {
	v := strings.ToLower(value)
	for _, marker := range []string{"dummy", "your-", "change-me", "placeholder", "testissuer"} {
		if strings.Contains(v, marker) {
			return true
		}
	}
	return false
}

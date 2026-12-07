// Package bff hosts the GraphQL BFF: authentication, orchestration across
// domain modules, and the schema/resolvers exposed to Flutter and Next.js.
package bff

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/labstack/echo/v5"
	"github.com/lestrrat-go/jwx/v3/jwk"
	"github.com/lestrrat-go/jwx/v3/jws"
	"github.com/lestrrat-go/jwx/v3/jwt"

	"github.com/JRAdams472/LENA2/internal/household"
	"github.com/JRAdams472/LENA2/internal/identity"
	"github.com/JRAdams472/LENA2/internal/platform/currentuser"
	"github.com/JRAdams472/LENA2/internal/platform/dbtx"
	"github.com/JRAdams472/LENA2/internal/platform/domainerr"
)

// AuthConfig configures which OIDC issuers and audiences are trusted.
// Audiences are paired with issuers by position, so a token's audience is
// only accepted when it matches the audience entry at the same index as its
// issuer. AdminEmails entries should be qualified as "issuer:email" so the
// same email cannot be promoted from an unrelated trusted issuer.
type AuthConfig struct {
	Issuers   []string
	Audiences []string
	// AdminEmails is a bootstrap allowlist: a user whose *provider-verified*
	// email is listed is promoted to the persisted 'admin' role on their
	// next request. Tokens without email_verified=true are never promoted.
	// Entries may be qualified as "issuer:email" (use the last colon as the
	// separator). A bare email is accepted only when exactly one issuer is
	// configured and is implicitly scoped to that issuer.
	AdminEmails []string
	// RequireApproval gates first-time sign-ins behind admin review
	// (LENA_REQUIRE_MEMBER_APPROVAL, default on). When false, new users
	// are auto-approved at provision time — the pre-LEN-127 behavior kept
	// for e2e and dev stacks.
	RequireApproval bool
}

// identityStore is the subset of identity.Service the authenticator needs;
// declared as an interface so tests can substitute a fake.
type identityStore interface {
	UpsertUser(ctx context.Context, provider, subject, email, displayName string) (identity.User, error)
	SetUserRole(ctx context.Context, userID int64, role string) error
	GetByID(ctx context.Context, userID int64) (identity.User, error)
	SetUserHousehold(ctx context.Context, userID, householdID int64, role string, expected *int64) error
	SetApprovalStatus(ctx context.Context, userID int64, status, by string) error
	CountActiveAdmins(ctx context.Context) (int64, error)
	ListActiveAdminIDs(ctx context.Context) ([]int64, error)
}

// sessionValidator is the subset of *session.Service the authenticator
// needs to accept LENA-issued access tokens (iss=lena).
type sessionValidator interface {
	Enabled() bool
	ValidateAccess(token string) (int64, error)
}

// lenaIssuer is the issuer claim on LENA-signed session access tokens.
// It can never collide with a real OIDC issuer (those are URLs), so a
// token bearing it is routed to the session path instead of JWKS.
const lenaIssuer = "lena"

// sessionAuthKey marks a request authenticated by a LENA session access
// token rather than a provider credential. The session-issuing endpoint
// refuses it: a short-lived access token must not be able to mint fresh
// refresh tokens, or stealing one would grant permanent access.
type sessionAuthKey struct{}

// withSessionAuth records that the request was authenticated by a LENA
// access token.
func withSessionAuth(ctx context.Context) context.Context {
	return context.WithValue(ctx, sessionAuthKey{}, true)
}

// isSessionAuth reports whether the request's credential was a LENA
// session access token.
func isSessionAuth(ctx context.Context) bool {
	v, _ := ctx.Value(sessionAuthKey{}).(bool)
	return v
}

// householdStore is the subset of household.Service the authenticator needs
// to ensure every resolved user has a default household and matching
// membership row (LEN-26), plus notification fan-out for access requests.
type householdStore interface {
	CreateHousehold(ctx context.Context, by string) (household.Household, error)
	JoinHousehold(ctx context.Context, householdID, userID int64, role, by string) (household.Membership, error)
	CreateNotification(ctx context.Context, userID int64, kind household.NotificationKind, householdID *int64, actorUserID *int64, inviteID *int64, foodEventID *int64) error
}

// Authenticator validates OIDC ID tokens and resolves the current user.
type Authenticator struct {
	identity            identityStore
	households          householdStore
	sessions            sessionValidator
	audiencesByIssuer   map[string][]string
	adminEmailsByIssuer map[string][]string
	requireApproval     bool
	httpc               *http.Client

	// jwks is guarded by an RW mutex: cache hits never block on a network
	// fetch, and per-issuer singleflight (inflight) means a slow provider
	// only delays tokens from that issuer — never the whole auth path.
	mu       sync.RWMutex
	jwks     map[string]*cachedKeySet
	inflight map[string]*jwksFetch

	// uow opens the ambient transaction for the bootstrap path that writes
	// household + membership + active pointer together. Nil in tests →
	// inline execution.
	uow dbtx.UnitOfWork

	// users caches the resolved identity row per issuer|subject so a burst
	// of requests from one token does not UpsertUser on every call.
	userMu sync.Mutex
	users  map[string]resolvedUser
}

type cachedKeySet struct {
	set       jwk.Set
	fetchedAt time.Time
	expiresAt time.Time
}

// jwksFetch coalesces concurrent refreshes for one issuer; waiters close
// over done and read set/err once it closes.
type jwksFetch struct {
	done chan struct{}
	set  jwk.Set
	err  error
}

// resolvedUser is a cached identity resolution result.
type resolvedUser struct {
	user      currentuser.User
	expiresAt time.Time
}

const (
	jwksCacheTTL = time.Hour
	// jwksMinRefreshInterval bounds how often a forced refresh can hit the
	// issuer: bursts of tokens signed by unknown keys must not amplify into
	// JWKS fetch storms against the provider.
	jwksMinRefreshInterval = 30 * time.Second
	// jwksFetchTimeout bounds the detached discovery+JWKS fetch. It is
	// independent of the request context so one slow issuer cannot stall
	// — or be cancelled by — unrelated requests.
	jwksFetchTimeout = 10 * time.Second
	// maxOIDCDocBytes bounds the OIDC discovery document and JWKS response
	// bodies so a hostile or misbehaving endpoint cannot exhaust memory.
	maxOIDCDocBytes = 1 << 20
	// userCacheTTL bounds how long a resolved user row is reused. A ban or
	// role change can lag by at most this much; the TTL is further capped
	// by the token's own expiry.
	userCacheTTL = 2 * time.Minute
	// userCacheMax bounds the resolved-user map; when full, expired
	// entries are swept before inserting.
	userCacheMax = 4096
)

// Sentinel auth errors let the middleware distinguish "your token is bad",
// "the identity store is unreachable", and "the issuer's JWKS endpoint is
// unreachable", mapping each to the appropriate HTTP status code.
var (
	errTokenInvalid   = errors.New("invalid token")
	errKeyDiscovery   = errors.New("key discovery failed")
	errIdentityStore  = errors.New("identity store unavailable")
	errAccountBanned  = errors.New("account is disabled")
	errAccountPending = errors.New("account_pending")
	errAccountDenied  = errors.New("account_denied")
)

// NewAuthenticator creates an Authenticator backed by the given identity
// and household services. The household service is used to ensure every
// resolved user has a household — created lazily on the cache-miss path so
// steady-state requests never write.
func NewAuthenticator(cfg AuthConfig, identitySvc identityStore, householdSvc householdStore) (*Authenticator, error) {
	audiences, err := zipIssuersAndAudiences(cfg.Issuers, cfg.Audiences)
	if err != nil {
		return nil, fmt.Errorf("auth config: %w", err)
	}
	adminEmails, err := groupAdminEmailsByIssuer(cfg.Issuers, cfg.AdminEmails)
	if err != nil {
		return nil, fmt.Errorf("auth config: %w", err)
	}
	return &Authenticator{
		identity:            identitySvc,
		households:          householdSvc,
		audiencesByIssuer:   audiences,
		adminEmailsByIssuer: adminEmails,
		requireApproval:     cfg.RequireApproval,
		httpc: &http.Client{
			Timeout: 10 * time.Second,
			// OIDC discovery and JWKS endpoints must be fetched directly:
			// following a redirect could silently re-target key material
			// to an attacker-controlled host.
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
		jwks:     make(map[string]*cachedKeySet),
		inflight: make(map[string]*jwksFetch),
		users:    make(map[string]resolvedUser),
	}, nil
}

// SetSessions attaches the session service used to validate LENA-issued
// access tokens (iss=lena). Nil/absent keeps OIDC-only authentication.
func (a *Authenticator) SetSessions(v sessionValidator) {
	a.sessions = v
}

// SetUnitOfWork attaches the ambient-transaction runner used by the
// default-household bootstrap so household, membership, and active-pointer
// writes commit atomically. Nil falls back to inline execution (tests).
func (a *Authenticator) SetUnitOfWork(uow dbtx.UnitOfWork) {
	a.uow = uow
}

func (a *Authenticator) unitOfWork() dbtx.UnitOfWork {
	if a.uow != nil {
		return a.uow
	}
	return dbtx.Inline()
}

// zipIssuersAndAudiences pairs the ith issuer with the ith audience. This
// prevents a token from issuer A being accepted solely because it carries
// an audience belonging to issuer B.
func zipIssuersAndAudiences(issuers, audiences []string) (map[string][]string, error) {
	if len(issuers) == 0 {
		return nil, errors.New("at least one issuer is required")
	}
	if len(audiences) == 0 {
		return nil, errors.New("at least one audience is required")
	}
	if len(issuers) != len(audiences) {
		return nil, fmt.Errorf("issuer count (%d) does not match audience count (%d); each issuer must have exactly one audience", len(issuers), len(audiences))
	}
	m := make(map[string][]string, len(issuers))
	for i, iss := range issuers {
		// Repeated issuers accumulate audiences — Apple signs tokens for
		// both the web Services ID and the iOS bundle ID under the same
		// issuer.
		m[iss] = append(m[iss], audiences[i])
	}
	return m, nil
}

// groupAdminEmailsByIssuer parses "issuer:email" entries into per-issuer
// admin allowlists. A bare email is only allowed when a single issuer is
// configured; otherwise the issuer prefix is required for safety.
func groupAdminEmailsByIssuer(issuers, adminEmails []string) (map[string][]string, error) {
	byIssuer := make(map[string][]string)
	if len(adminEmails) == 0 {
		return byIssuer, nil
	}
	singleIssuer := len(issuers) == 1
	for _, raw := range adminEmails {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		issuer, email := splitProviderScoped(raw)
		if issuer == "" {
			if !singleIssuer {
				return nil, fmt.Errorf("admin email %q is missing an issuer qualifier; required when multiple issuers are configured", raw)
			}
			issuer = issuers[0]
		}
		if !slices.Contains(issuers, issuer) {
			return nil, fmt.Errorf("admin email %q references unknown issuer %q", raw, issuer)
		}
		byIssuer[issuer] = append(byIssuer[issuer], email)
	}
	return byIssuer, nil
}

// splitProviderScoped splits "provider:value" at the last colon, which is
// safe because email addresses cannot contain colons. It returns an empty
// provider when no qualifier is present.
func splitProviderScoped(s string) (provider, value string) {
	if i := strings.LastIndex(s, ":"); i > 0 {
		return strings.TrimSpace(s[:i]), strings.TrimSpace(s[i+1:])
	}
	return "", strings.TrimSpace(s)
}

// Middleware validates the bearer token on every request, upserts the
// corresponding identity.users row, and stores the CurrentUser in context.
// Requests without a valid token are rejected with 401 before reaching any
// handler.
func (a *Authenticator) Middleware() echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c *echo.Context) error {
			raw, err := extractBearer(c.Request())
			if err != nil {
				return echo.NewHTTPError(http.StatusUnauthorized, err.Error())
			}

			ctx := c.Request().Context()
			user, viaSession, err := a.authenticate(ctx, raw)
			if err != nil {
				a.logAuthError(c, err)
				switch {
				case errors.Is(err, errKeyDiscovery), errors.Is(err, errIdentityStore):
					c.Response().Header().Set("Retry-After", "5")
					return echo.NewHTTPError(http.StatusServiceUnavailable, "authentication service unavailable")
				// Pending and denied are 403s with machine-readable bodies so
				// clients render the approval gate instead of logging out.
				case errors.Is(err, errAccountPending):
					return echo.NewHTTPError(http.StatusForbidden, "account_pending")
				case errors.Is(err, errAccountDenied):
					return echo.NewHTTPError(http.StatusForbidden, "account_denied")
				default:
					// Generic body — the reason is logged above; echoing it
					// leaks verifier internals (issuer lists, claim names).
					return echo.NewHTTPError(http.StatusUnauthorized, "unauthorized")
				}
			}

			if viaSession {
				ctx = withSessionAuth(ctx)
			}
			c.SetRequest(c.Request().WithContext(currentuser.WithUser(ctx, user)))
			return next(c)
		}
	}
}

// logAuthError records the cause of an authentication failure for ops and
// security review, redacting the raw token itself.
func (a *Authenticator) logAuthError(c *echo.Context, err error) {
	requestID := c.Response().Header().Get(echo.HeaderXRequestID)
	issuer := c.Request().Header.Get("X-Issuer")
	subject := c.Request().Header.Get("X-Subject")
	switch {
	case errors.Is(err, errKeyDiscovery), errors.Is(err, errIdentityStore):
		slog.Default().Error("auth backend failure",
			"request_id", requestID,
			"issuer", issuer,
			"subject_hash", hashSubject(subject),
			"reason", err.Error(),
		)
	default:
		slog.Default().Warn("auth failure",
			"request_id", requestID,
			"issuer", issuer,
			"subject_hash", hashSubject(subject),
			"reason", err.Error(),
		)
	}
}

// hashSubject provides a short, stable identifier for logging without
// exposing the raw external subject.
func hashSubject(subject string) string {
	if subject == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(subject))
	return hex.EncodeToString(sum[:])[:16]
}

// authenticate routes on the token's issuer claim: LENA-issued session
// tokens go to the session validator, everything else to the OIDC/JWKS
// path. The bool result reports whether a session credential was used.
func (a *Authenticator) authenticate(ctx context.Context, raw string) (currentuser.User, bool, error) {
	unverified, err := jwt.ParseInsecure([]byte(raw))
	if err != nil {
		return currentuser.User{}, false, fmt.Errorf("%w: parse token: %w", errTokenInvalid, err)
	}

	issuer, ok := unverified.Issuer()
	if !ok {
		return currentuser.User{}, false, fmt.Errorf("%w: token has no issuer", errTokenInvalid)
	}
	if issuer == lenaIssuer {
		u, err := a.authenticateSession(ctx, raw, unverified)
		return u, err == nil, err
	}
	u, err := a.authenticateOIDC(ctx, raw)
	return u, false, err
}

// authenticateSession validates a LENA-signed access token and resolves
// the user by its sub claim. No upsert runs here — sessions are only
// issued after a provider credential already created the identity row.
func (a *Authenticator) authenticateSession(ctx context.Context, raw string, unverified jwt.Token) (currentuser.User, error) {
	if a.sessions == nil || !a.sessions.Enabled() {
		return currentuser.User{}, fmt.Errorf("%w: session issuer not configured", errTokenInvalid)
	}
	userID, err := a.sessions.ValidateAccess(raw)
	if err != nil {
		return currentuser.User{}, fmt.Errorf("%w: verify session token: %w", errTokenInvalid, err)
	}
	subject := strconv.FormatInt(userID, 10)
	if cu, ok := a.cachedUser(lenaIssuer, subject); ok {
		return cu, nil
	}

	u, err := a.identity.GetByID(ctx, userID)
	if err != nil {
		return currentuser.User{}, fmt.Errorf("%w: load session user: %w", errIdentityStore, err)
	}
	// Status can flip after the session was minted: deny/revoke kills
	// refresh families immediately, but outstanding access tokens keep
	// working until their TTL — re-checking here closes that window.
	if !u.IsActive {
		return currentuser.User{}, fmt.Errorf("%w: account is disabled", errAccountBanned)
	}
	if u.IsPending() {
		return currentuser.User{}, errAccountPending
	}
	if u.IsDenied() {
		return currentuser.User{}, errAccountDenied
	}
	if u.HouseholdID == nil {
		if err := a.ensureDefaultHousehold(ctx, &u); err != nil {
			return currentuser.User{}, fmt.Errorf("%w: ensure household: %w", errIdentityStore, err)
		}
	}

	cu := toCurrentUser(u)
	ttl := userCacheTTL
	if exp, ok := unverified.Expiration(); ok {
		if rem := time.Until(exp); rem < ttl {
			ttl = rem
		}
	}
	a.cacheUser(lenaIssuer, subject, cu, ttl)
	return cu, nil
}

// oidcClaims is the verified provider identity extracted from a token:
// issuer (also the login's provider key), subject, and profile claims.
type oidcClaims struct {
	issuer        string
	subject       string
	email         string
	name          string
	emailVerified bool
	nonce         string
	exp           time.Time
}

// verifyOIDCToken validates a provider ID token against the configured
// issuer allowlist and JWKS and extracts its claims. It never touches the
// identity store — callers that need persistence call it then decide.
func (a *Authenticator) verifyOIDCToken(ctx context.Context, raw string) (oidcClaims, error) {
	unverified, err := jwt.ParseInsecure([]byte(raw))
	if err != nil {
		return oidcClaims{}, fmt.Errorf("%w: parse token: %w", errTokenInvalid, err)
	}
	issuer, ok := unverified.Issuer()
	if !ok {
		return oidcClaims{}, fmt.Errorf("%w: token has no issuer", errTokenInvalid)
	}
	if _, ok := a.audiencesByIssuer[issuer]; !ok {
		return oidcClaims{}, fmt.Errorf("%w: issuer %q is not allowed", errTokenInvalid, issuer)
	}

	token, err := a.parseVerifiedToken(ctx, issuer, raw)
	if err != nil {
		return oidcClaims{}, err
	}

	audience, ok := token.Audience()
	if !ok {
		return oidcClaims{}, fmt.Errorf("%w: token has no audience claim", errTokenInvalid)
	}
	if !containsAny(a.audiencesByIssuer[issuer], audience) {
		return oidcClaims{}, fmt.Errorf("%w: audience %v is not allowed for issuer %q", errTokenInvalid, audience, issuer)
	}

	subject, ok := token.Subject()
	if !ok || subject == "" {
		return oidcClaims{}, fmt.Errorf("%w: token has no subject", errTokenInvalid)
	}

	var email, name string
	if err := token.Get("email", &email); err != nil {
		return oidcClaims{}, fmt.Errorf("%w: token email claim: %w", errTokenInvalid, err)
	}
	if token.Has("name") {
		if err := token.Get("name", &name); err != nil {
			return oidcClaims{}, fmt.Errorf("%w: token name claim: %w", errTokenInvalid, err)
		}
	}

	// A missing or malformed claim simply means "not verified". Apple
	// returns this as either a boolean or the string "true"/"false".
	var emailVerified bool
	if err := token.Get("email_verified", &emailVerified); err != nil {
		var verified string
		if err := token.Get("email_verified", &verified); err == nil {
			emailVerified = verified == "true"
		}
	}

	// nonce is echoed from the authorize request when the flow supplies
	// one (server-side code exchange); absent on plain bearer tokens.
	var nonce string
	_ = token.Get("nonce", &nonce)

	exp, _ := token.Expiration()
	return oidcClaims{
		issuer:        issuer,
		subject:       subject,
		email:         email,
		name:          name,
		emailVerified: emailVerified,
		nonce:         nonce,
		exp:           exp,
	}, nil
}

// parseVerifiedToken validates the token signature against the issuer's
// JWKS, retrying once with refreshed keys when the kid is absent from the
// cached set — the issuer may have rotated signing keys inside our cache
// window. Only a token whose kid is missing can be fixed by re-fetching;
// any other failure (expiry, bad claims) is not worth a refresh. The
// forced refresh is rate-limited inside keySetForIssuer.
func (a *Authenticator) parseVerifiedToken(ctx context.Context, issuer, raw string) (jwt.Token, error) {
	keySet, err := a.keySetForIssuer(ctx, issuer, false)
	if err != nil {
		return nil, fmt.Errorf("%w: load jwks for issuer %q: %w", errKeyDiscovery, issuer, err)
	}
	token, err := jwt.Parse([]byte(raw), jwt.WithKeySet(keySet), jwt.WithValidate(true))
	if err != nil {
		if kid := signingKeyID(raw); kid == "" || !a.cachedSetHasKey(issuer, kid) {
			if refreshed, refErr := a.keySetForIssuer(ctx, issuer, true); refErr == nil {
				token, err = jwt.Parse([]byte(raw), jwt.WithKeySet(refreshed), jwt.WithValidate(true))
			}
		}
		if err != nil {
			return nil, fmt.Errorf("%w: verify token: %w", errTokenInvalid, err)
		}
	}
	return token, nil
}

// VerifyProviderCredential validates a provider credential without
// touching the identity store — the account-linking flow uses it to prove
// a sign-in before binding it to an existing user. OIDC providers verify
// via JWKS; the issuer claim is the provider key.
func (a *Authenticator) VerifyProviderCredential(ctx context.Context, raw string) (issuer, subject, email, name string, err error) {
	claims, err := a.verifyOIDCToken(ctx, raw)
	if err != nil {
		return "", "", "", "", err
	}
	return claims.issuer, claims.subject, claims.email, claims.name, nil
}

// ProvisionUser resolves a verified non-OIDC provider identity to a LENA
// user — upsert, household backfill, ban check, and admin bootstrap, the
// same pipeline the OIDC path runs after token verification. Used by
// provider sign-in endpoints (e.g. Discord code exchange).
func (a *Authenticator) ProvisionUser(ctx context.Context, provider, subject, email, name string, emailVerified bool) (currentuser.User, error) {
	return a.provisionUser(ctx, oidcClaims{
		issuer:        provider,
		subject:       subject,
		email:         email,
		name:          name,
		emailVerified: emailVerified,
	})
}

func (a *Authenticator) authenticateOIDC(ctx context.Context, raw string) (currentuser.User, error) {
	claims, err := a.verifyOIDCToken(ctx, raw)
	if err != nil {
		return currentuser.User{}, err
	}
	return a.provisionUser(ctx, claims)
}

// provisionUser resolves a verified provider identity to a LENA user:
// upsert, default-household backfill, ban check, and admin bootstrap —
// shared by the OIDC middleware path and non-OIDC provider sign-ins
// (e.g. Discord code exchange).
func (a *Authenticator) provisionUser(ctx context.Context, claims oidcClaims) (currentuser.User, error) {
	issuer, subject, email, name := claims.issuer, claims.subject, claims.email, claims.name
	emailVerified := claims.emailVerified

	if cu, ok := a.cachedUser(issuer, subject); ok {
		return cu, nil
	}

	u, err := a.identity.UpsertUser(ctx, issuer, subject, email, name)
	if err != nil {
		return currentuser.User{}, fmt.Errorf("%w: upsert user: %w", errIdentityStore, err)
	}

	// Banned users are rejected on every request: the JWT stays
	// cryptographically valid until expiry, but the API refuses to serve
	// the account while is_active is false. Checked before the approval
	// gate so an explicit ban always wins over every other state.
	if !u.IsActive {
		return currentuser.User{}, fmt.Errorf("%w: account is disabled", errAccountBanned)
	}

	// Approval gate (LEN-127). New user rows land 'pending'; they must be
	// resolved to 'approved' before any household data is provisioned or
	// served. Three paths approve automatically:
	//   1. the gate is disabled (e2e/dev stacks),
	//   2. the verified email is in LENA_ADMIN_EMAILS, or
	//   3. the deployment has zero active admins — the first sign-in
	//      bootstraps as admin so a fresh install can never lock out.
	// A denied status is an explicit admin decision and is never undone
	// here — not even by the admin allowlist.
	if u.IsPending() {
		adminListed := emailVerified && containsFold(a.adminEmailsByIssuer[issuer], u.Email)
		switch {
		case !a.requireApproval || adminListed:
			if err := a.approveProvisionedUser(ctx, &u); err != nil {
				return currentuser.User{}, err
			}
		default:
			admins, err := a.identity.CountActiveAdmins(ctx)
			if err != nil {
				return currentuser.User{}, fmt.Errorf("%w: count admins: %w", errIdentityStore, err)
			}
			if admins == 0 {
				if err := a.approveProvisionedUser(ctx, &u); err != nil {
					return currentuser.User{}, err
				}
				if err := a.identity.SetUserRole(ctx, u.UserID, identity.RoleAdmin); err != nil {
					return currentuser.User{}, fmt.Errorf("%w: bootstrap admin user: %w", errIdentityStore, err)
				}
				u.Role = identity.RoleAdmin
				slog.Default().Info("audit",
					"action", "bootstrap_admin",
					"actor", u.Email,
					"target_id", u.UserID,
					"provider", issuer,
				)
			} else {
				if u.JustCreated {
					a.notifyAdminsOfAccessRequest(ctx, u)
				}
				return currentuser.User{}, errAccountPending
			}
		}
	}
	if u.IsDenied() {
		return currentuser.User{}, errAccountDenied
	}

	// Every user must carry a household before any household-scoped data
	// is served. Users created before migration 0028 (or upserted between
	// the schema change and this deploy) get a default household here, on
	// the cache-miss path only. Pending users never reach this point.
	if u.HouseholdID == nil {
		if err := a.ensureDefaultHousehold(ctx, &u); err != nil {
			return currentuser.User{}, fmt.Errorf("%w: ensure household: %w", errIdentityStore, err)
		}
	}

	// Bootstrap admin access: users whose provider-verified email is
	// configured in LENA_ADMIN_EMAILS are promoted to the persisted admin
	// role here so the role survives across logins. An unverified or absent
	// email claim must never trigger promotion. The admin email must be
	// scoped to the same issuer the token came from.
	if adminList := a.adminEmailsByIssuer[issuer]; u.Role != identity.RoleAdmin && emailVerified && containsFold(adminList, u.Email) {
		if err := a.identity.SetUserRole(ctx, u.UserID, identity.RoleAdmin); err != nil {
			return currentuser.User{}, fmt.Errorf("%w: promote admin user: %w", errIdentityStore, err)
		}
		u.Role = identity.RoleAdmin
		slog.Default().Info("audit",
			"action", "promote_admin",
			"actor", u.Email,
			"target_id", u.UserID,
			"provider", issuer,
		)
	}

	cu := toCurrentUser(u)
	// Cap the cache entry by the token's own expiry so a cached resolution
	// never outlives the credential it was minted for.
	ttl := userCacheTTL
	if !claims.exp.IsZero() {
		if rem := time.Until(claims.exp); rem < ttl {
			ttl = rem
		}
	}
	a.cacheUser(issuer, subject, cu, ttl)
	return cu, nil
}

// approveProvisionedUser flips a pending user to approved inside the
// provisioning path — used by the gate-disabled, admin-allowlist, and
// zero-admin bootstrap paths.
func (a *Authenticator) approveProvisionedUser(ctx context.Context, u *identity.User) error {
	if err := a.identity.SetApprovalStatus(ctx, u.UserID, identity.StatusApproved, u.Email); err != nil {
		return fmt.Errorf("%w: approve user: %w", errIdentityStore, err)
	}
	u.ApprovalStatus = identity.StatusApproved
	return nil
}

// notifyAdminsOfAccessRequest fans an in-app access-request notification
// out to every active site admin. Best-effort: a delivery failure is
// logged but never blocks the pending response the new user sees.
func (a *Authenticator) notifyAdminsOfAccessRequest(ctx context.Context, u identity.User) {
	adminIDs, err := a.identity.ListActiveAdminIDs(ctx)
	if err != nil {
		slog.Default().Error("access request notification fan-out failed",
			"reason", err.Error(),
			"target_id", u.UserID,
		)
		return
	}
	for _, id := range adminIDs {
		if err := a.households.CreateNotification(ctx, id, household.KindAccessRequested, nil, &u.UserID, nil, nil); err != nil {
			slog.Default().Warn("access request notification delivery failed",
				"admin_id", id,
				"target_id", u.UserID,
				"reason", err.Error(),
			)
		}
	}
	slog.Default().Info("audit",
		"action", "access_request",
		"actor", u.Email,
		"target_id", u.UserID,
		"provider", u.Provider,
	)
}

// toCurrentUser projects the identity row into the request-scoped user.
func toCurrentUser(u identity.User) currentuser.User {
	cu := currentuser.User{
		UserID:          u.UserID,
		Provider:        u.Provider,
		ExternalSubject: u.ExternalSubject,
		Email:           u.Email,
		DisplayName:     u.DisplayName,
		IsAdmin:         u.IsAdmin(),
		IsSearchable:    u.IsSearchable,
		HouseholdRole:   u.HouseholdRole,
	}
	if u.HouseholdID != nil {
		cu.HouseholdID = *u.HouseholdID
	}
	return cu
}

// ensureDefaultHousehold creates a household for a user who has none,
// writes their owner membership (LEN-26: household.household_member is the
// source of truth for member lists), and assigns it as the active
// household — all in one ambient transaction. If a concurrent resolution
// or invite accept assigned a household first (ErrConflict), the whole
// tx rolls back and the already-assigned household is adopted after a
// re-read.
func (a *Authenticator) ensureDefaultHousehold(ctx context.Context, u *identity.User) error {
	var hh household.Household
	err := a.unitOfWork().InTx(ctx, func(ctx context.Context) error {
		var err error
		hh, err = a.households.CreateHousehold(ctx, u.Email)
		if err != nil {
			return err
		}
		if _, err := a.households.JoinHousehold(ctx, hh.HouseholdID, u.UserID, identity.HouseholdRoleOwner, u.Email); err != nil {
			return err
		}
		return a.identity.SetUserHousehold(ctx, u.UserID, hh.HouseholdID, identity.HouseholdRoleOwner, nil)
	})
	if err != nil {
		if !errors.Is(err, domainerr.ErrConflict) {
			return err
		}
		fresh, err := a.identity.GetByID(ctx, u.UserID)
		if err != nil {
			return err
		}
		if fresh.HouseholdID == nil {
			return errors.New("household assignment conflicted but user still has none")
		}
		// The winning flow wrote the membership; upsert is defensive and
		// converges on retry when it raced a membership write that has not
		// committed yet.
		if _, err := a.households.JoinHousehold(ctx, *fresh.HouseholdID, u.UserID, fresh.HouseholdRole, u.Email); err != nil {
			return err
		}
		*u = fresh
		return nil
	}
	u.HouseholdID = &hh.HouseholdID
	u.HouseholdRole = identity.HouseholdRoleOwner
	return nil
}

// InvalidateUser drops the cached identity resolution for
// provider|subject so the next request re-reads household membership and
// searchability. Household mutations (invite accept, leave, profile
// searchability changes) call this to avoid serving stale scope.
func (a *Authenticator) InvalidateUser(provider, subject string) {
	a.userMu.Lock()
	defer a.userMu.Unlock()
	delete(a.users, provider+"\x00"+subject)
}

// InvalidateUserID evicts every cached resolution whose user ID matches —
// used when the resolver knows a member's ID but not their provider and
// subject (e.g. the inviter in an invite-accept flow). The cache is small
// (userCacheMax), so a scan is cheap.
func (a *Authenticator) InvalidateUserID(_ context.Context, userID int64) {
	a.userMu.Lock()
	defer a.userMu.Unlock()
	for k, e := range a.users {
		if e.user.UserID == userID {
			delete(a.users, k)
		}
	}
}

// cachedUser returns the previously resolved identity for issuer|subject
// when it is still fresh. A role change or ban can lag by at most
// userCacheTTL — the tradeoff accepted to keep a request burst from
// hammering UpsertUser.
func (a *Authenticator) cachedUser(issuer, subject string) (currentuser.User, bool) {
	a.userMu.Lock()
	defer a.userMu.Unlock()
	e, ok := a.users[issuer+"\x00"+subject]
	if !ok || time.Now().After(e.expiresAt) {
		return currentuser.User{}, false
	}
	return e.user, true
}

// cacheUser stores the resolved user, sweeping expired entries when the
// map grows past userCacheMax.
func (a *Authenticator) cacheUser(issuer, subject string, u currentuser.User, ttl time.Duration) {
	if ttl <= 0 {
		return
	}
	a.userMu.Lock()
	defer a.userMu.Unlock()
	if len(a.users) >= userCacheMax {
		now := time.Now()
		for k, e := range a.users {
			if now.After(e.expiresAt) {
				delete(a.users, k)
			}
		}
	}
	a.users[issuer+"\x00"+subject] = resolvedUser{user: u, expiresAt: time.Now().Add(ttl)}
}

// keySetForIssuer returns a cached JWKS for the issuer, refreshing it when
// the cache is empty, stale, or forceRefresh is set (used after a
// signature-verification failure to handle key rotation).
//
// Network fetches are never made under the lock: concurrent refreshes for
// one issuer coalesce onto a single in-flight fetch, callers holding a
// usable (even stale) cached set return it immediately while the refresh
// proceeds, and the fetch runs on a detached context so one request's
// cancellation cannot kill the shared refresh for the issuer.
func (a *Authenticator) keySetForIssuer(ctx context.Context, issuer string, forceRefresh bool) (jwk.Set, error) {
	now := time.Now()

	a.mu.RLock()
	entry, cached := a.jwks[issuer]
	a.mu.RUnlock()

	if cached {
		if !forceRefresh && now.Before(entry.expiresAt) {
			return entry.set, nil
		}
		if forceRefresh && now.Sub(entry.fetchedAt) < jwksMinRefreshInterval {
			return entry.set, nil
		}
	}

	a.mu.Lock()
	if f, running := a.inflight[issuer]; running {
		a.mu.Unlock()
		// Stale-while-revalidate: a non-forced caller with any cached set
		// uses it rather than queuing behind the in-flight fetch. A forced
		// refresh (key rotation) must wait for the fresh set — the stale
		// one provably lacks the token's kid.
		if cached && !forceRefresh {
			return entry.set, nil
		}
		select {
		case <-f.done:
			return f.set, f.err
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	f := &jwksFetch{done: make(chan struct{})}
	a.inflight[issuer] = f
	a.mu.Unlock()

	complete := func(set jwk.Set, err error) {
		a.mu.Lock()
		defer a.mu.Unlock()
		if err == nil {
			a.jwks[issuer] = &cachedKeySet{set: set, fetchedAt: time.Now(), expiresAt: time.Now().Add(jwksCacheTTL)}
		}
		f.set, f.err = set, err
		close(f.done)
		delete(a.inflight, issuer)
	}

	// Detached from the request's cancellation: one caller cancelling must
	// not kill the shared refresh for everyone else authenticating to this
	// issuer. WithoutCancel still carries request-scoped values.
	if cached && !forceRefresh {
		// A stale-but-usable set is served immediately while the refresh
		// proceeds in the background.
		go func() {
			fetchCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), jwksFetchTimeout)
			defer cancel()
			set, err := a.fetchKeySet(fetchCtx, issuer)
			complete(set, err)
		}()
		return entry.set, nil
	}
	fetchCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), jwksFetchTimeout)
	set, err := a.fetchKeySet(fetchCtx, issuer)
	cancel()
	complete(set, err)
	if err != nil && cached {
		// A failed forced refresh still falls back to the cached set; the
		// signature check against it is what actually decides validity.
		return entry.set, nil
	}
	return set, err
}

// fetchKeySet performs the OIDC discovery + JWKS fetch for an issuer on
// the given context.
func (a *Authenticator) fetchKeySet(ctx context.Context, issuer string) (jwk.Set, error) {
	jwksURI, err := a.discoverJWKSURI(ctx, issuer)
	if err != nil {
		return nil, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, jwksURI, nil)
	if err != nil {
		return nil, err
	}
	resp, err := a.httpc.Do(req)
	if err != nil {
		return nil, fmt.Errorf("fetch jwks: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("fetch jwks: status %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxOIDCDocBytes))
	if err != nil {
		return nil, fmt.Errorf("fetch jwks: read body: %w", err)
	}
	set, err := jwk.Parse(body)
	if err != nil {
		return nil, fmt.Errorf("fetch jwks: parse body: %w", err)
	}
	return set, nil
}

// cachedSetHasKey reports whether the issuer's cached JWKS already
// contains the given key id.
func (a *Authenticator) cachedSetHasKey(issuer, kid string) bool {
	a.mu.RLock()
	defer a.mu.RUnlock()
	entry, ok := a.jwks[issuer]
	if !ok {
		return false
	}
	_, found := entry.set.LookupKeyID(kid)
	return found
}

// signingKeyID extracts the JWS protected header's kid without verifying
// the signature; it is used only to decide whether a JWKS refresh could
// possibly help.
func signingKeyID(raw string) string {
	msg, err := jws.Parse([]byte(raw))
	if err != nil || len(msg.Signatures()) == 0 {
		return ""
	}
	kid, _ := msg.Signatures()[0].ProtectedHeaders().KeyID()
	return kid
}

// discoverJWKSURI resolves the issuer's JWKS endpoint via OIDC discovery
// (RFC/OIDC well-known configuration), so adding a new OIDC provider only
// requires adding its issuer/audience to configuration.
func (a *Authenticator) discoverJWKSURI(ctx context.Context, issuer string) (string, error) {
	discoveryURL := strings.TrimRight(issuer, "/") + "/.well-known/openid-configuration"

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, discoveryURL, nil)
	if err != nil {
		return "", err
	}

	resp, err := a.httpc.Do(req)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("discovery request to %s returned status %d", discoveryURL, resp.StatusCode)
	}

	var doc struct {
		JWKSURI string `json:"jwks_uri"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxOIDCDocBytes)).Decode(&doc); err != nil {
		return "", fmt.Errorf("decode discovery document: %w", err)
	}
	if doc.JWKSURI == "" {
		return "", fmt.Errorf("discovery document for %s has no jwks_uri", issuer)
	}

	return doc.JWKSURI, nil
}

func extractBearer(r *http.Request) (string, error) {
	header := r.Header.Get(echo.HeaderAuthorization)
	const prefix = "Bearer "
	if !strings.HasPrefix(header, prefix) {
		return "", fmt.Errorf("authorization header missing bearer token")
	}
	token := strings.TrimSpace(strings.TrimPrefix(header, prefix))
	if token == "" {
		return "", fmt.Errorf("authorization header missing bearer token")
	}
	return token, nil
}

// containsFold reports whether value matches a list entry
// case-insensitively, as is correct for email comparisons.
func containsFold(list []string, value string) bool {
	return slices.ContainsFunc(list, func(v string) bool {
		return strings.EqualFold(v, value)
	})
}

func containsAny(allowed, values []string) bool {
	return slices.ContainsFunc(values, func(v string) bool {
		return slices.Contains(allowed, v)
	})
}

package bff

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/labstack/echo/v5"
	"github.com/lestrrat-go/jwx/v3/jwa"
	"github.com/lestrrat-go/jwx/v3/jwk"
	"github.com/lestrrat-go/jwx/v3/jwt"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/JRAdams472/LENA2/internal/household"
	"github.com/JRAdams472/LENA2/internal/identity"
	"github.com/JRAdams472/LENA2/internal/platform/currentuser"
)

// fakeIdentityStore records UpsertUser/SetUserRole calls for assertions.
type fakeIdentityStore struct {
	user           identity.User
	inactive       bool
	upsertErr      error
	upsertCalls    int32
	roleCalls      int32
	lastRole       string
	lastUserID     int64
	roleErr        error
	getByIDErr     error
	householdErr   error
	householdCalls int32
	adminCount     int64
	adminIDs       []int64
	approvalErr    error
	statusCalls    int32
	lastStatus     string
}

func (f *fakeIdentityStore) UpsertUser(_ context.Context, provider, subject, email, _ string) (identity.User, error) {
	atomic.AddInt32(&f.upsertCalls, 1)
	if f.upsertErr != nil {
		return identity.User{}, f.upsertErr
	}
	u := f.user
	u.Provider = provider
	u.ExternalSubject = subject
	u.Email = email
	u.IsActive = !f.inactive
	return u, nil
}

func (f *fakeIdentityStore) SetUserRole(_ context.Context, userID int64, role string) error {
	atomic.AddInt32(&f.roleCalls, 1)
	f.lastUserID = userID
	f.lastRole = role
	return f.roleErr
}

func (f *fakeIdentityStore) GetByID(_ context.Context, _ int64) (identity.User, error) {
	if f.getByIDErr != nil {
		return identity.User{}, f.getByIDErr
	}
	return f.user, nil
}

func (f *fakeIdentityStore) SetUserHousehold(_ context.Context, userID, householdID int64, role string, _ *int64) error {
	atomic.AddInt32(&f.householdCalls, 1)
	if f.householdErr != nil {
		return f.householdErr
	}
	f.user.HouseholdID = &householdID
	f.user.HouseholdRole = role
	f.lastUserID = userID
	return nil
}

func (f *fakeIdentityStore) SetApprovalStatus(_ context.Context, userID int64, status, _ string) error {
	atomic.AddInt32(&f.statusCalls, 1)
	f.lastUserID = userID
	f.lastStatus = status
	if f.approvalErr != nil {
		return f.approvalErr
	}
	f.user.ApprovalStatus = status
	return nil
}

func (f *fakeIdentityStore) CountActiveAdmins(context.Context) (int64, error) {
	return f.adminCount, nil
}

func (f *fakeIdentityStore) ListActiveAdminIDs(context.Context) ([]int64, error) {
	return f.adminIDs, nil
}

// fakeHouseholdStore records CreateHousehold calls for assertions.
type fakeHouseholdStore struct {
	createErr   error
	createCalls int32
	nextID      int64
	notifCalls  int32
	notifIDs    []int64
	notifKind   household.NotificationKind
	notifErr    error
}

func (f *fakeHouseholdStore) CreateHousehold(_ context.Context, _ string) (household.Household, error) {
	atomic.AddInt32(&f.createCalls, 1)
	if f.createErr != nil {
		return household.Household{}, f.createErr
	}
	id := f.nextID
	if id == 0 {
		id = 1000
	}
	return household.Household{HouseholdID: id}, nil
}

func (f *fakeHouseholdStore) JoinHousehold(_ context.Context, householdID, userID int64, role, _ string) (household.Membership, error) {
	return household.Membership{HouseholdID: householdID, UserID: userID, Role: role}, nil
}

func (f *fakeHouseholdStore) CreateNotification(_ context.Context, userID int64, kind household.NotificationKind, _ *int64, _ *int64, _ *int64, _ *int64) error {
	atomic.AddInt32(&f.notifCalls, 1)
	f.notifIDs = append(f.notifIDs, userID)
	f.notifKind = kind
	return f.notifErr
}

// jwksIssuer is a test OIDC issuer serving discovery + a swappable JWKS.
type jwksIssuer struct {
	server *httptest.Server
	set    atomic.Value // jwk.Set
}

func newJWKSKey(t *testing.T, kid string) (*rsa.PrivateKey, jwk.Set) {
	t.Helper()
	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	pub, err := jwk.Import(priv.Public())
	if err != nil {
		t.Fatalf("import public key: %v", err)
	}
	_ = pub.Set(jwk.KeyIDKey, kid)
	_ = pub.Set(jwk.AlgorithmKey, jwa.RS256())
	set := jwk.NewSet()
	_ = set.AddKey(pub)
	return priv, set
}

func newJWKSIssuer(t *testing.T, initial jwk.Set) *jwksIssuer {
	t.Helper()
	iss := &jwksIssuer{}
	iss.set.Store(initial)
	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{
			"issuer":   iss.server.URL,
			"jwks_uri": iss.server.URL + "/jwks",
		})
	})
	mux.HandleFunc("/jwks", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(iss.set.Load())
	})
	iss.server = httptest.NewServer(mux)
	t.Cleanup(iss.server.Close)
	return iss
}

func signToken(t *testing.T, priv *rsa.PrivateKey, kid, issuer, audience, subject, email string, extraClaims map[string]any) string {
	t.Helper()
	return signTokenWithOptionalName(t, priv, kid, issuer, audience, subject, email, true, extraClaims)
}

func signTokenWithoutName(t *testing.T, priv *rsa.PrivateKey, kid, issuer, audience, subject, email string, extraClaims map[string]any) string {
	t.Helper()
	return signTokenWithOptionalName(t, priv, kid, issuer, audience, subject, email, false, extraClaims)
}

func signTokenWithOptionalName(t *testing.T, priv *rsa.PrivateKey, kid, issuer, audience, subject, email string, includeName bool, extraClaims map[string]any) string {
	t.Helper()
	key, err := jwk.Import(priv)
	if err != nil {
		t.Fatalf("import private key: %v", err)
	}
	_ = key.Set(jwk.KeyIDKey, kid)
	now := time.Now()
	b := jwt.NewBuilder().
		Issuer(issuer).
		Audience([]string{audience}).
		Subject(subject).
		IssuedAt(now).
		Expiration(now.Add(time.Hour)).
		Claim("email", email)
	if includeName {
		b = b.Claim("name", "Test User")
	}
	for k, v := range extraClaims {
		b = b.Claim(k, v)
	}
	tok, err := b.Build()
	if err != nil {
		t.Fatalf("build token: %v", err)
	}
	signed, err := jwt.Sign(tok, jwt.WithKey(jwa.RS256(), key))
	if err != nil {
		t.Fatalf("sign token: %v", err)
	}
	return string(signed)
}

func TestAuthenticateValidToken(t *testing.T) {
	priv, set := newJWKSKey(t, "key-a")
	iss := newJWKSIssuer(t, set)
	store := &fakeIdentityStore{user: identity.User{UserID: 7, Role: identity.RoleMember}}
	a := mustNewAuthenticator(t, AuthConfig{
		Issuers:   []string{iss.server.URL},
		Audiences: []string{"lena-client"},
	}, store)

	raw := signToken(t, priv, "key-a", iss.server.URL, "lena-client", "sub-1", "user@example.com", nil)
	u, _, err := a.authenticate(context.Background(), raw)
	if err != nil {
		t.Fatalf("authenticate: %v", err)
	}
	if u.UserID != 7 || u.Email != "user@example.com" || u.IsAdmin {
		t.Fatalf("unexpected user: %+v", u)
	}
}

func TestVerifyOIDCTokenAllowsMissingName(t *testing.T) {
	priv, set := newJWKSKey(t, "key-a")
	iss := newJWKSIssuer(t, set)
	a := mustNewAuthenticator(t, AuthConfig{
		Issuers:   []string{iss.server.URL},
		Audiences: []string{"lena-client"},
	}, &fakeIdentityStore{})

	raw := signTokenWithoutName(t, priv, "key-a", iss.server.URL, "lena-client", "sub-no-name", "apple@example.com", nil)
	claims, err := a.verifyOIDCToken(context.Background(), raw)
	require.NoError(t, err)
	assert.Equal(t, "sub-no-name", claims.subject)
	assert.Equal(t, "apple@example.com", claims.email)
	assert.Empty(t, claims.name)
}

func TestVerifyOIDCTokenAcceptsStringEmailVerified(t *testing.T) {
	priv, set := newJWKSKey(t, "key-a")
	iss := newJWKSIssuer(t, set)
	a := mustNewAuthenticator(t, AuthConfig{
		Issuers:   []string{iss.server.URL},
		Audiences: []string{"lena-client"},
	}, &fakeIdentityStore{})

	for _, tc := range []struct {
		value any
		want  bool
	}{
		{value: "true", want: true},
		{value: "false", want: false},
		{value: true, want: true},
	} {
		raw := signToken(t, priv, "key-a", iss.server.URL, "lena-client", "sub-verified", "u@example.com", map[string]any{"email_verified": tc.value})
		claims, err := a.verifyOIDCToken(context.Background(), raw)
		require.NoError(t, err)
		assert.Equal(t, tc.want, claims.emailVerified)
	}
}

func TestVerifyOIDCTokenRejectsMalformedName(t *testing.T) {
	priv, set := newJWKSKey(t, "key-a")
	iss := newJWKSIssuer(t, set)
	a := mustNewAuthenticator(t, AuthConfig{
		Issuers:   []string{iss.server.URL},
		Audiences: []string{"lena-client"},
	}, &fakeIdentityStore{})

	raw := signTokenWithoutName(t, priv, "key-a", iss.server.URL, "lena-client", "sub-bad-name", "u@example.com", map[string]any{"name": 42})
	_, err := a.verifyOIDCToken(context.Background(), raw)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "token name claim")
}

func TestAuthenticateKeyRotation(t *testing.T) {
	privA, setA := newJWKSKey(t, "key-a")
	privB, setB := newJWKSKey(t, "key-b")
	iss := newJWKSIssuer(t, setA)
	store := &fakeIdentityStore{user: identity.User{UserID: 1, Role: identity.RoleMember}}
	a := mustNewAuthenticator(t, AuthConfig{
		Issuers:   []string{iss.server.URL},
		Audiences: []string{"lena-client"},
	}, store)

	// Warm the cache with key set A.
	rawA := signToken(t, privA, "key-a", iss.server.URL, "lena-client", "sub-1", "u@example.com", nil)
	if _, _, err := a.authenticate(context.Background(), rawA); err != nil {
		t.Fatalf("warm-up authenticate: %v", err)
	}

	// Issuer rotates to key set B; a token signed with B fails the first
	// verify against the cached set A, then succeeds after the forced
	// cache-bust re-fetch. Age the cached entry past the minimum refresh
	// interval so the forced refresh is allowed to hit the issuer.
	a.mu.Lock()
	a.jwks[iss.server.URL].fetchedAt = time.Now().Add(-jwksMinRefreshInterval)
	a.mu.Unlock()
	iss.set.Store(setB)
	rawB := signToken(t, privB, "key-b", iss.server.URL, "lena-client", "sub-1", "u@example.com", nil)
	u, _, err := a.authenticate(context.Background(), rawB)
	if err != nil {
		t.Fatalf("authenticate after rotation: %v", err)
	}
	if u.UserID != 1 {
		t.Fatalf("unexpected user id %d", u.UserID)
	}
}

func TestAuthenticateRejects(t *testing.T) {
	priv, set := newJWKSKey(t, "key-a")
	iss := newJWKSIssuer(t, set)
	store := &fakeIdentityStore{user: identity.User{UserID: 1}}
	a := mustNewAuthenticator(t, AuthConfig{
		Issuers:   []string{iss.server.URL},
		Audiences: []string{"lena-client"},
	}, store)

	t.Run("malformed token", func(t *testing.T) {
		if _, _, err := a.authenticate(context.Background(), "not-a-jwt"); err == nil {
			t.Fatal("expected error")
		}
	})
	t.Run("disallowed issuer", func(t *testing.T) {
		raw := signToken(t, priv, "key-a", "https://evil.example.com", "lena-client", "s", "e@x.com", nil)
		if _, _, err := a.authenticate(context.Background(), raw); err == nil {
			t.Fatal("expected error")
		}
	})
	t.Run("wrong audience", func(t *testing.T) {
		raw := signToken(t, priv, "key-a", iss.server.URL, "other-client", "s", "e@x.com", nil)
		if _, _, err := a.authenticate(context.Background(), raw); err == nil {
			t.Fatal("expected error")
		}
	})
	t.Run("upsert failure", func(t *testing.T) {
		bad := &fakeIdentityStore{upsertErr: errors.New("db down")}
		a2 := mustNewAuthenticator(t, AuthConfig{
			Issuers:   []string{iss.server.URL},
			Audiences: []string{"lena-client"},
		}, bad)
		raw := signToken(t, priv, "key-a", iss.server.URL, "lena-client", "s", "e@x.com", nil)
		if _, _, err := a2.authenticate(context.Background(), raw); err == nil {
			t.Fatal("expected error")
		}
	})
	t.Run("banned user is rejected", func(t *testing.T) {
		banned := &fakeIdentityStore{user: identity.User{UserID: 5, Role: identity.RoleMember}, inactive: true}
		a2 := mustNewAuthenticator(t, AuthConfig{
			Issuers:   []string{iss.server.URL},
			Audiences: []string{"lena-client"},
		}, banned)
		raw := signToken(t, priv, "key-a", iss.server.URL, "lena-client", "s", "e@x.com", nil)
		_, _, err := a2.authenticate(context.Background(), raw)
		require.Error(t, err)
		assert.ErrorContains(t, err, "disabled")
	})
	t.Run("banned admin-list email is not promoted", func(t *testing.T) {
		banned := &fakeIdentityStore{user: identity.User{UserID: 6, Role: identity.RoleMember}, inactive: true}
		a2 := mustNewAuthenticator(t, AuthConfig{
			Issuers:     []string{iss.server.URL},
			Audiences:   []string{"lena-client"},
			AdminEmails: []string{"e@x.com"},
		}, banned)
		raw := signToken(t, priv, "key-a", iss.server.URL, "lena-client", "s", "e@x.com",
			map[string]any{"email_verified": true})
		_, _, err := a2.authenticate(context.Background(), raw)
		require.Error(t, err)
		assert.Zero(t, atomic.LoadInt32(&banned.roleCalls))
	})
}

func TestAuthenticateAdminPromotion(t *testing.T) {
	priv, set := newJWKSKey(t, "key-a")
	iss := newJWKSIssuer(t, set)
	store := &fakeIdentityStore{user: identity.User{UserID: 9, Role: identity.RoleMember}}
	a := mustNewAuthenticator(t, AuthConfig{
		Issuers:     []string{iss.server.URL},
		Audiences:   []string{"lena-client"},
		AdminEmails: []string{"admin@example.com"},
	}, store)

	raw := signToken(t, priv, "key-a", iss.server.URL, "lena-client", "sub-9", "admin@example.com",
		map[string]any{"email_verified": true})
	u, _, err := a.authenticate(context.Background(), raw)
	if err != nil {
		t.Fatalf("authenticate: %v", err)
	}
	if !u.IsAdmin {
		t.Fatal("expected promoted user to be admin")
	}
	if atomic.LoadInt32(&store.roleCalls) != 1 || store.lastUserID != 9 || store.lastRole != identity.RoleAdmin {
		t.Fatalf("expected SetUserRole(9, admin), got calls=%d uid=%d role=%s", store.roleCalls, store.lastUserID, store.lastRole)
	}
}

// An allowlisted email must not promote when the provider did not verify
// it, or when the claim is absent entirely.
func TestAuthenticateAdminPromotionRequiresVerifiedEmail(t *testing.T) {
	priv, set := newJWKSKey(t, "key-a")
	iss := newJWKSIssuer(t, set)

	for _, tc := range []struct {
		name  string
		extra map[string]any
	}{
		{name: "claim absent", extra: nil},
		{name: "claim false", extra: map[string]any{"email_verified": false}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := &fakeIdentityStore{user: identity.User{UserID: 9, Role: identity.RoleMember}}
			a := mustNewAuthenticator(t, AuthConfig{
				Issuers:     []string{iss.server.URL},
				Audiences:   []string{"lena-client"},
				AdminEmails: []string{"admin@example.com"},
			}, store)

			raw := signToken(t, priv, "key-a", iss.server.URL, "lena-client", "sub-9", "admin@example.com", tc.extra)
			u, _, err := a.authenticate(context.Background(), raw)
			if err != nil {
				t.Fatalf("authenticate: %v", err)
			}
			if u.IsAdmin {
				t.Fatal("unverified email must not be promoted to admin")
			}
			if atomic.LoadInt32(&store.roleCalls) != 0 {
				t.Fatalf("expected no SetUserRole call, got %d", store.roleCalls)
			}
		})
	}
}

func TestAuthMiddleware(t *testing.T) {
	priv, set := newJWKSKey(t, "key-a")
	iss := newJWKSIssuer(t, set)
	store := &fakeIdentityStore{user: identity.User{UserID: 3}}
	a := mustNewAuthenticator(t, AuthConfig{
		Issuers:   []string{iss.server.URL},
		Audiences: []string{"lena-client"},
	}, store)

	e := echo.New()
	e.Use(a.Middleware())
	e.POST("/graphql", func(c *echo.Context) error {
		u, ok := currentuser.FromContext(c.Request().Context())
		if !ok || u.UserID != 3 {
			return c.NoContent(http.StatusInternalServerError)
		}
		return c.NoContent(http.StatusOK)
	})

	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/graphql", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("missing token: got %d, want 401", rec.Code)
	}

	raw := signToken(t, priv, "key-a", iss.server.URL, "lena-client", "sub-3", "u@example.com", nil)
	req := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/graphql", nil)
	req.Header.Set(echo.HeaderAuthorization, "Bearer "+raw)
	rec = httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("valid token: got %d, want 200", rec.Code)
	}
}

// mustNewAuthenticator wraps NewAuthenticator and fails the test if the
// auth configuration is invalid, keeping test setup concise.
func mustNewAuthenticator(t *testing.T, cfg AuthConfig, store identityStore) *Authenticator {
	t.Helper()
	return mustNewAuthenticatorWithHouseholds(t, cfg, store, &fakeHouseholdStore{})
}

func mustNewAuthenticatorWithHouseholds(t *testing.T, cfg AuthConfig, store identityStore, households householdStore) *Authenticator {
	t.Helper()
	a, err := NewAuthenticator(cfg, store, households)
	require.NoError(t, err)
	return a
}

func TestExtractBearer(t *testing.T) {
	cases := []struct {
		name    string
		header  string
		want    string
		wantErr bool
	}{
		{name: "valid", header: "Bearer abc.def.ghi", want: "abc.def.ghi"},
		{name: "missing header", header: "", wantErr: true},
		{name: "wrong scheme", header: "Basic abc", wantErr: true},
		{name: "empty token", header: "Bearer ", wantErr: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, "/graphql", nil)
			if err != nil {
				t.Fatalf("unexpected error building request: %v", err)
			}
			if tc.header != "" {
				req.Header.Set(echo.HeaderAuthorization, tc.header)
			}

			got, err := extractBearer(req)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error, got none")
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestContainsFold(t *testing.T) {
	list := []string{"Admin@Example.com"}
	if !containsFold(list, "admin@example.com") {
		t.Fatal("expected case-insensitive match")
	}
	if containsFold(list, "other@example.com") {
		t.Fatal("expected no match")
	}
}

func TestContainsAny(t *testing.T) {
	allowed := []string{"client-a", "client-b"}
	if !containsAny(allowed, []string{"client-c", "client-b"}) {
		t.Fatal("expected match on client-b")
	}
	if containsAny(allowed, []string{"client-c", "client-d"}) {
		t.Fatal("expected no match")
	}
}

func TestAuthenticateCachesResolvedUser(t *testing.T) {
	priv, set := newJWKSKey(t, "key-a")
	iss := newJWKSIssuer(t, set)
	store := &fakeIdentityStore{user: identity.User{UserID: 7, Role: identity.RoleMember}}
	a := mustNewAuthenticator(t, AuthConfig{
		Issuers:   []string{iss.server.URL},
		Audiences: []string{"lena-client"},
	}, store)

	raw := signToken(t, priv, "key-a", iss.server.URL, "lena-client", "sub-1", "u@example.com", nil)
	for i := 0; i < 10; i++ {
		if _, _, err := a.authenticate(context.Background(), raw); err != nil {
			t.Fatalf("authenticate %d: %v", i, err)
		}
	}
	if got := atomic.LoadInt32(&store.upsertCalls); got != 1 {
		t.Fatalf("UpsertUser called %d times, want 1", got)
	}
}

func TestKeySetStaleWhileRevalidate(t *testing.T) {
	_, set := newJWKSKey(t, "key-a")

	// Issuer that serves discovery but hangs on JWKS fetches.
	var slow *httptest.Server
	block := make(chan struct{})
	slow = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/jwks" {
			<-block
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{"jwks_uri": slow.URL + "/jwks"})
	}))
	defer slow.Close()
	defer close(block) // unblock handlers before Close waits on them

	store := &fakeIdentityStore{user: identity.User{UserID: 7, Role: identity.RoleMember}}
	a := mustNewAuthenticator(t, AuthConfig{
		Issuers:   []string{slow.URL},
		Audiences: []string{"lena-client"},
	}, store)

	// Pre-seed an expired cached entry.
	a.mu.Lock()
	a.jwks[slow.URL] = &cachedKeySet{set: set, fetchedAt: time.Now().Add(-2 * jwksCacheTTL), expiresAt: time.Now().Add(-time.Second)}
	a.mu.Unlock()

	// The stale set must be served immediately rather than queuing behind
	// the in-flight refresh.
	done := make(chan error, 1)
	go func() {
		got, err := a.keySetForIssuer(context.Background(), slow.URL, false)
		if err != nil {
			done <- err
			return
		}
		if got == nil {
			done <- errors.New("nil key set")
			return
		}
		done <- nil
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("keySetForIssuer: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("stale key set was not served while refresh was in flight")
	}
}

func TestKeySetSlowIssuerDoesNotBlockOthers(t *testing.T) {
	privA, _ := newJWKSKey(t, "key-a")
	privB, setB := newJWKSKey(t, "key-b")
	issB := newJWKSIssuer(t, setB)

	// Issuer A hangs on both discovery and JWKS.
	block := make(chan struct{})
	slow := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, _ *http.Request) {
		<-block
	}))
	defer slow.Close()
	defer close(block) // unblock handlers before Close waits on them

	store := &fakeIdentityStore{user: identity.User{UserID: 7, Role: identity.RoleMember}}
	a := mustNewAuthenticator(t, AuthConfig{
		Issuers:   []string{slow.URL, issB.server.URL},
		Audiences: []string{"lena-client", "lena-client"},
	}, store)

	// Kick off an auth against the slow issuer; it will block inside the
	// detached fetch until the test ends.
	slowDone := make(chan error, 1)
	go func() {
		raw := signToken(t, privA, "key-a", slow.URL, "lena-client", "sub-slow", "s@example.com", nil)
		_, _, err := a.authenticate(context.Background(), raw)
		slowDone <- err
	}()
	time.Sleep(50 * time.Millisecond)

	// A token from the healthy issuer must authenticate promptly.
	raw := signToken(t, privB, "key-b", issB.server.URL, "lena-client", "sub-fast", "f@example.com", nil)
	done := make(chan error, 1)
	go func() {
		_, _, err := a.authenticate(context.Background(), raw)
		done <- err
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("authenticate against fast issuer: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("fast issuer auth stalled behind slow issuer")
	}
}

// fakeSessionValidator stubs the session service for the iss=lena path.
type fakeSessionValidator struct {
	enabled bool
	userID  int64
	err     error
	calls   int32
}

func (f *fakeSessionValidator) Enabled() bool { return f.enabled }

func (f *fakeSessionValidator) ValidateAccess(string) (int64, error) {
	atomic.AddInt32(&f.calls, 1)
	return f.userID, f.err
}

// signLenaToken mints an iss=lena JWT; the fake validator never checks
// the signature, so a throwaway HS256 key suffices.
func signLenaToken(t *testing.T, subject string) string {
	t.Helper()
	tok, err := jwt.NewBuilder().
		Issuer(lenaIssuer).
		Subject(subject).
		IssuedAt(time.Now()).
		Expiration(time.Now().Add(15 * time.Minute)).
		Build()
	require.NoError(t, err)
	signed, err := jwt.Sign(tok, jwt.WithKey(jwa.HS256(), []byte("test-secret")))
	require.NoError(t, err)
	return string(signed)
}

func TestAuthenticateSessionToken(t *testing.T) {
	hhID := int64(9)
	store := &fakeIdentityStore{user: identity.User{
		UserID:      7,
		Provider:    "https://accounts.google.com",
		Email:       "user@example.com",
		IsActive:    true,
		Role:        identity.RoleMember,
		HouseholdID: &hhID,
	}}
	a := mustNewAuthenticator(t, AuthConfig{
		Issuers:   []string{"https://accounts.google.com"},
		Audiences: []string{"lena-client"},
	}, store)
	sv := &fakeSessionValidator{enabled: true, userID: 7}
	a.SetSessions(sv)

	u, viaSession, err := a.authenticate(context.Background(), signLenaToken(t, "7"))
	require.NoError(t, err)
	assert.True(t, viaSession)
	assert.Equal(t, int64(7), u.UserID)
	assert.Equal(t, int64(9), u.HouseholdID)
	// The session path must never upsert — the identity row already exists.
	assert.Zero(t, atomic.LoadInt32(&store.upsertCalls))
}

func TestAuthenticateSessionToken_Rejects(t *testing.T) {
	hhID := int64(9)
	active := &fakeIdentityStore{user: identity.User{UserID: 7, IsActive: true, HouseholdID: &hhID}}
	cfg := AuthConfig{
		Issuers:   []string{"https://accounts.google.com"},
		Audiences: []string{"lena-client"},
	}

	t.Run("no session service", func(t *testing.T) {
		a := mustNewAuthenticator(t, cfg, active)
		_, _, err := a.authenticate(context.Background(), signLenaToken(t, "7"))
		require.ErrorIs(t, err, errTokenInvalid)
	})
	t.Run("sessions disabled", func(t *testing.T) {
		a := mustNewAuthenticator(t, cfg, active)
		a.SetSessions(&fakeSessionValidator{enabled: false})
		_, _, err := a.authenticate(context.Background(), signLenaToken(t, "7"))
		require.ErrorIs(t, err, errTokenInvalid)
	})
	t.Run("invalid session token", func(t *testing.T) {
		a := mustNewAuthenticator(t, cfg, active)
		a.SetSessions(&fakeSessionValidator{enabled: true, err: errors.New("bad sig")})
		_, _, err := a.authenticate(context.Background(), signLenaToken(t, "7"))
		require.ErrorIs(t, err, errTokenInvalid)
	})
	t.Run("store failure", func(t *testing.T) {
		bad := &fakeIdentityStore{getByIDErr: errors.New("db down")}
		a := mustNewAuthenticator(t, cfg, bad)
		a.SetSessions(&fakeSessionValidator{enabled: true, userID: 7})
		_, _, err := a.authenticate(context.Background(), signLenaToken(t, "7"))
		require.ErrorIs(t, err, errIdentityStore)
	})
	t.Run("banned user", func(t *testing.T) {
		banned := &fakeIdentityStore{user: identity.User{UserID: 7, IsActive: false, HouseholdID: &hhID}}
		a := mustNewAuthenticator(t, cfg, banned)
		a.SetSessions(&fakeSessionValidator{enabled: true, userID: 7})
		_, _, err := a.authenticate(context.Background(), signLenaToken(t, "7"))
		require.ErrorIs(t, err, errAccountBanned)
	})
}

func TestMiddleware_SessionAuthMarked(t *testing.T) {
	hhID := int64(9)
	store := &fakeIdentityStore{user: identity.User{UserID: 7, IsActive: true, HouseholdID: &hhID}}
	a := mustNewAuthenticator(t, AuthConfig{
		Issuers:   []string{"https://accounts.google.com"},
		Audiences: []string{"lena-client"},
	}, store)
	a.SetSessions(&fakeSessionValidator{enabled: true, userID: 7})

	e := echo.New()
	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/graphql", nil)
	req.Header.Set(echo.HeaderAuthorization, "Bearer "+signLenaToken(t, "7"))
	rec := httptest.NewRecorder()
	c := e.NewContext(req, rec)

	var sawSession bool
	h := a.Middleware()(func(c *echo.Context) error {
		sawSession = isSessionAuth(c.Request().Context())
		_, ok := currentuser.FromContext(c.Request().Context())
		assert.True(t, ok)
		return c.NoContent(http.StatusOK)
	})
	require.NoError(t, h(c))
	assert.True(t, sawSession, "session-authenticated request must carry the marker")
}

func TestHashSubject(t *testing.T) {
	assert.Equal(t, "", hashSubject(""))
	// The logged identifier is a real digest — the raw subject (or a
	// prefix of it) must never appear.
	got := hashSubject("123456789012345678901")
	want := "84ed10bcfb6360d8" // hex(sha256(subject))[:16]
	sum := sha256.Sum256([]byte("123456789012345678901"))
	assert.Equal(t, hex.EncodeToString(sum[:])[:16], got)
	assert.Equal(t, want, got)
	assert.Equal(t, 16, len(got))
	assert.NotContains(t, got, "1234567890123456")
}

// --- LEN-127 approval gate ---

func TestProvisionApprovalGate(t *testing.T) {
	priv, set := newJWKSKey(t, "key-a")
	iss := newJWKSIssuer(t, set)
	cfg := func(extra ...func(*AuthConfig)) AuthConfig {
		c := AuthConfig{
			Issuers:         []string{iss.server.URL},
			Audiences:       []string{"lena-client"},
			RequireApproval: true,
		}
		for _, f := range extra {
			f(&c)
		}
		return c
	}
	pending := func() *fakeIdentityStore {
		return &fakeIdentityStore{
			user:       identity.User{UserID: 11, Role: identity.RoleMember, ApprovalStatus: identity.StatusPending, JustCreated: true},
			adminCount: 1,
			adminIDs:   []int64{1},
		}
	}
	token := func(email string) string {
		return signToken(t, priv, "key-a", iss.server.URL, "lena-client", "sub-11", email,
			map[string]any{"email_verified": true})
	}

	t.Run("new user is pending, not provisioned, admins notified", func(t *testing.T) {
		store := pending()
		hh := &fakeHouseholdStore{}
		a := mustNewAuthenticatorWithHouseholds(t, cfg(), store, hh)

		_, _, err := a.authenticate(context.Background(), token("new@example.com"))
		require.ErrorIs(t, err, errAccountPending)
		// No household is provisioned and nothing is cached for a pending user.
		assert.Zero(t, atomic.LoadInt32(&hh.createCalls))
		assert.Zero(t, atomic.LoadInt32(&store.householdCalls))
		assert.Equal(t, []int64{1}, hh.notifIDs)
		assert.Equal(t, household.KindAccessRequested, hh.notifKind)
	})

	t.Run("repeat pending request does not re-notify", func(t *testing.T) {
		store := pending()
		hh := &fakeHouseholdStore{}
		a := mustNewAuthenticatorWithHouseholds(t, cfg(), store, hh)

		raw := token("new@example.com")
		_, _, err := a.authenticate(context.Background(), raw)
		require.ErrorIs(t, err, errAccountPending)
		// Second sign-in: the row exists, so JustCreated is false and no
		// duplicate admin notification fires.
		store.user.JustCreated = false
		_, _, err = a.authenticate(context.Background(), raw)
		require.ErrorIs(t, err, errAccountPending)
		assert.Equal(t, int32(1), atomic.LoadInt32(&hh.notifCalls))
	})

	t.Run("denied user gets a distinct error and no retry", func(t *testing.T) {
		store := &fakeIdentityStore{user: identity.User{
			UserID: 11, Role: identity.RoleMember, ApprovalStatus: identity.StatusDenied,
		}}
		a := mustNewAuthenticator(t, cfg(), store)
		_, _, err := a.authenticate(context.Background(), token("new@example.com"))
		require.ErrorIs(t, err, errAccountDenied)
	})

	t.Run("gate disabled auto-approves", func(t *testing.T) {
		store := pending()
		a := mustNewAuthenticator(t, cfg(func(c *AuthConfig) { c.RequireApproval = false }), store)
		u, _, err := a.authenticate(context.Background(), token("new@example.com"))
		require.NoError(t, err)
		assert.Equal(t, int64(11), u.UserID)
		assert.Equal(t, identity.StatusApproved, store.lastStatus)
	})

	t.Run("admin allowlist email auto-approves", func(t *testing.T) {
		store := pending()
		a := mustNewAuthenticator(t, cfg(func(c *AuthConfig) {
			c.AdminEmails = []string{"boss@example.com"}
		}), store)
		u, _, err := a.authenticate(context.Background(), token("boss@example.com"))
		require.NoError(t, err)
		assert.True(t, u.IsAdmin)
		assert.Equal(t, identity.StatusApproved, store.lastStatus)
		assert.Equal(t, identity.RoleAdmin, store.lastRole)
	})

	t.Run("zero admins bootstraps the first sign-in as admin", func(t *testing.T) {
		store := pending()
		store.adminCount = 0
		hh := &fakeHouseholdStore{}
		a := mustNewAuthenticatorWithHouseholds(t, cfg(), store, hh)
		u, _, err := a.authenticate(context.Background(), token("first@example.com"))
		require.NoError(t, err)
		assert.True(t, u.IsAdmin)
		assert.Equal(t, identity.RoleAdmin, store.lastRole)
		assert.Zero(t, atomic.LoadInt32(&hh.notifCalls))
	})

	t.Run("unverified email never skips the gate via allowlist", func(t *testing.T) {
		store := pending()
		a := mustNewAuthenticator(t, cfg(func(c *AuthConfig) {
			c.AdminEmails = []string{"boss@example.com"}
		}), store)
		raw := signToken(t, priv, "key-a", iss.server.URL, "lena-client", "sub-11", "boss@example.com", nil)
		_, _, err := a.authenticate(context.Background(), raw)
		require.ErrorIs(t, err, errAccountPending)
	})
}

func TestProvisionApprovalGate_Middleware(t *testing.T) {
	priv, set := newJWKSKey(t, "key-a")
	iss := newJWKSIssuer(t, set)

	for _, tc := range []struct {
		name   string
		status string
		code   int
		body   string
	}{
		{"pending", identity.StatusPending, http.StatusForbidden, "account_pending"},
		{"denied", identity.StatusDenied, http.StatusForbidden, "account_denied"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := &fakeIdentityStore{
				user:       identity.User{UserID: 11, ApprovalStatus: tc.status},
				adminCount: 1,
			}
			a := mustNewAuthenticator(t, AuthConfig{
				Issuers:         []string{iss.server.URL},
				Audiences:       []string{"lena-client"},
				RequireApproval: true,
			}, store)

			e := echo.New()
			e.Use(a.Middleware())
			e.POST("/graphql", func(c *echo.Context) error { return c.NoContent(http.StatusOK) })

			raw := signToken(t, priv, "key-a", iss.server.URL, "lena-client", "sub-11", "u@example.com", nil)
			req := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/graphql", nil)
			req.Header.Set(echo.HeaderAuthorization, "Bearer "+raw)
			rec := httptest.NewRecorder()
			e.ServeHTTP(rec, req)

			assert.Equal(t, tc.code, rec.Code)
			assert.Contains(t, rec.Body.String(), tc.body)
		})
	}
}

func TestAuthenticateSession_ApprovalStatus(t *testing.T) {
	hhID := int64(9)
	cfg := AuthConfig{
		Issuers:   []string{"https://accounts.google.com"},
		Audiences: []string{"lena-client"},
	}
	for _, tc := range []struct {
		name   string
		status string
		want   error
	}{
		{"pending", identity.StatusPending, errAccountPending},
		{"denied", identity.StatusDenied, errAccountDenied},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := &fakeIdentityStore{user: identity.User{
				UserID: 7, IsActive: true, HouseholdID: &hhID, ApprovalStatus: tc.status,
			}}
			a := mustNewAuthenticator(t, cfg, store)
			a.SetSessions(&fakeSessionValidator{enabled: true, userID: 7})
			_, _, err := a.authenticate(context.Background(), signLenaToken(t, "7"))
			require.ErrorIs(t, err, tc.want)
		})
	}
}

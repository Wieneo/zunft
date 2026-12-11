// Package auth wires server-side sessions (scs), the middleware that loads the logged-in user,
// and the OIDC authorization-code flow (with PKCE). Zunft has no local passwords.
package auth

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"

	"github.com/alexedwards/scs/pgxstore"
	"github.com/alexedwards/scs/v2"
	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/oauth2"

	"zunft/internal/config"
	"zunft/internal/core"
)

const (
	keyUserID       = "uid"
	keyOIDCState    = "oidc_state"
	keyOIDCNonce    = "oidc_nonce"
	keyOIDCVerifier = "oidc_verifier"
)

func NewSessionManager(pool *pgxpool.Pool, cfg config.Config) *scs.SessionManager {
	sm := scs.New()
	sm.Store = pgxstore.New(pool)
	sm.Lifetime = cfg.SessionTTL
	sm.IdleTimeout = cfg.SessionIdle
	sm.Cookie.Name = "zunft_session"
	sm.Cookie.HttpOnly = true
	sm.Cookie.SameSite = http.SameSiteLaxMode
	sm.Cookie.Secure = *cfg.CookieSecure
	sm.Cookie.Persist = true
	return sm
}

// Login starts an authenticated session for the user (renewing the token to prevent fixation).
func Login(ctx context.Context, sm *scs.SessionManager, userID uuid.UUID) error {
	if err := sm.RenewToken(ctx); err != nil {
		return err
	}
	sm.Put(ctx, keyUserID, userID.String())
	return nil
}

func Logout(ctx context.Context, sm *scs.SessionManager) error {
	return sm.Destroy(ctx)
}

// Middleware loads the logged-in user (if any) into the request context.
func Middleware(sm *scs.SessionManager, c *core.Core, log *slog.Logger) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ctx := r.Context()
			if raw := sm.GetString(ctx, keyUserID); raw != "" {
				if id, err := uuid.Parse(raw); err == nil {
					u, err := c.User(ctx, id)
					switch {
					case err == nil:
						ctx = core.WithUser(ctx, u)
					case errors.Is(err, core.ErrNotFound):
						_ = sm.Destroy(ctx)
					default:
						log.Error("load user", "err", err)
					}
				}
			}
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

// ---- OIDC -----------------------------------------------------------------

type OIDC struct {
	cfg      config.Config
	core     *core.Core
	sm       *scs.SessionManager
	log      *slog.Logger
	provider *oidc.Provider
	verifier *oidc.IDTokenVerifier
	oauth    oauth2.Config
}

// NewOIDC discovers the identity provider.
func NewOIDC(ctx context.Context, cfg config.Config, c *core.Core, sm *scs.SessionManager, log *slog.Logger) (*OIDC, error) {
	if err := cfg.RequireOIDC(); err != nil {
		return nil, err
	}
	provider, err := oidc.NewProvider(ctx, cfg.OIDCIssuer)
	if err != nil {
		return nil, fmt.Errorf("oidc discovery for %s: %w", cfg.OIDCIssuer, err)
	}
	return &OIDC{
		cfg: cfg, core: c, sm: sm, log: log, provider: provider,
		verifier: provider.Verifier(&oidc.Config{ClientID: cfg.OIDCClientID}),
		oauth: oauth2.Config{
			ClientID:     cfg.OIDCClientID,
			ClientSecret: cfg.OIDCClientSecret,
			Endpoint:     provider.Endpoint(),
			RedirectURL:  cfg.BaseURL + "/auth/oidc/callback",
			Scopes:       cfg.OIDCScopes,
		},
	}, nil
}

func (o *OIDC) Routes(r chi.Router) {
	r.Get("/auth/oidc/login", o.login)
	r.Get("/auth/oidc/callback", o.callback)
}

func randomString() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

func (o *OIDC) login(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	state, nonce, verifier := randomString(), randomString(), oauth2.GenerateVerifier()
	o.sm.Put(ctx, keyOIDCState, state)
	o.sm.Put(ctx, keyOIDCNonce, nonce)
	o.sm.Put(ctx, keyOIDCVerifier, verifier)
	http.Redirect(w, r, o.oauth.AuthCodeURL(state, oidc.Nonce(nonce), oauth2.S256ChallengeOption(verifier)), http.StatusFound)
}

func (o *OIDC) fail(w http.ResponseWriter, r *http.Request, msg string, err error) {
	o.log.Warn("oidc login failed", "reason", msg, "err", err)
	http.Redirect(w, r, "/login?error="+url.QueryEscape(msg), http.StatusFound)
}

func (o *OIDC) callback(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	if e := r.URL.Query().Get("error"); e != "" {
		o.fail(w, r, "The identity provider reported: "+e, nil)
		return
	}
	state := o.sm.PopString(ctx, keyOIDCState)
	nonce := o.sm.PopString(ctx, keyOIDCNonce)
	verifier := o.sm.PopString(ctx, keyOIDCVerifier)
	if state == "" || r.URL.Query().Get("state") != state {
		o.fail(w, r, "Login expired, please try again.", nil)
		return
	}
	token, err := o.oauth.Exchange(ctx, r.URL.Query().Get("code"), oauth2.VerifierOption(verifier))
	if err != nil {
		o.fail(w, r, "Could not complete the login.", err)
		return
	}
	rawID, ok := token.Extra("id_token").(string)
	if !ok {
		o.fail(w, r, "The identity provider did not return an ID token.", nil)
		return
	}
	idToken, err := o.verifier.Verify(ctx, rawID)
	if err != nil || idToken.Nonce != nonce {
		o.fail(w, r, "Invalid ID token.", err)
		return
	}
	claims := map[string]any{}
	if err := idToken.Claims(&claims); err != nil {
		o.fail(w, r, "Invalid ID token claims.", err)
		return
	}
	// Merge userinfo claims (some providers only put groups or email there).
	if info, err := o.provider.UserInfo(ctx, oauth2.StaticTokenSource(token)); err == nil {
		extra := map[string]any{}
		if err := info.Claims(&extra); err == nil {
			for k, v := range extra {
				if _, exists := claims[k]; !exists {
					claims[k] = v
				}
			}
		}
	}
	user, err := o.core.LoginOIDC(ctx, core.OIDCIdentity{
		Subject:     idToken.Subject,
		Email:       stringClaim(claims, "email"),
		DisplayName: firstNonEmpty(stringClaim(claims, "name"), stringClaim(claims, "preferred_username")),
		Groups:      stringListClaim(claims, o.cfg.OIDCGroupsClaim),
	})
	if err != nil {
		o.fail(w, r, "Could not create your account.", err)
		return
	}
	if err := Login(ctx, o.sm, user.ID); err != nil {
		o.fail(w, r, "Could not start a session.", err)
		return
	}
	http.Redirect(w, r, "/", http.StatusFound)
}

func stringClaim(claims map[string]any, key string) string {
	s, _ := claims[key].(string)
	return s
}

// stringListClaim accepts both ["a","b"] and "a" (some identity providers emit a single string).
func stringListClaim(claims map[string]any, key string) []string {
	switch v := claims[key].(type) {
	case []any:
		out := make([]string, 0, len(v))
		for _, x := range v {
			if s, ok := x.(string); ok {
				out = append(out, s)
			}
		}
		return out
	case string:
		return []string{v}
	}
	return nil
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

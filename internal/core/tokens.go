package core

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base32"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"zunft/internal/db/dbq"
)

// Token is a personal access token, e.g. for OpenCode or Crush to use Zunft's MCP server.
// The secret is shown once at creation and never stored.
type Token struct {
	ID         uuid.UUID  `json:"id"`
	Name       string     `json:"name"`
	Prefix     string     `json:"prefix" doc:"The token's first characters, to recognise it"`
	CreatedAt  time.Time  `json:"createdAt"`
	ExpiresAt  time.Time  `json:"expiresAt"`
	LastUsedAt *time.Time `json:"lastUsedAt,omitempty"`
}

const (
	tokenPrefix   = "zft_"
	MaxTokenValid = 365 * 24 * time.Hour
)

func tokenFrom(t dbq.ApiToken) Token {
	return Token{ID: t.ID, Name: t.Name, Prefix: t.Prefix, CreatedAt: t.CreatedAt, ExpiresAt: t.ExpiresAt, LastUsedAt: t.LastUsedAt}
}

func hashToken(secret string) []byte {
	h := sha256.Sum256([]byte(secret))
	return h[:]
}

// CreateToken issues a token for u, valid for the given duration. It returns the secret once.
func (c *Core) CreateToken(ctx context.Context, u User, name string, valid time.Duration) (Token, string, error) {
	name = strings.TrimSpace(name)
	if name == "" || len(name) > 80 {
		return Token{}, "", Invalid("Name is required and must be at most 80 characters.")
	}
	if valid < 24*time.Hour || valid > MaxTokenValid {
		return Token{}, "", Invalid("Validity must be 1 to 365 days.")
	}
	raw := make([]byte, 20)
	_, _ = rand.Read(raw)
	secret := tokenPrefix + strings.ToLower(base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(raw))
	prefix := secret[:len(tokenPrefix)+6]
	var tok Token
	err := c.inTx(ctx, func(q *dbq.Queries) error {
		row, err := q.InsertToken(ctx, dbq.InsertTokenParams{
			UserID: u.ID, Name: name, Prefix: prefix, TokenHash: hashToken(secret), ExpiresAt: time.Now().Add(valid),
		})
		if err != nil {
			return err
		}
		tok = tokenFrom(row)
		return WriteAudit(ctx, q, UserActor(u), "token.create", name, map[string]any{"prefix": prefix, "expiresAt": tok.ExpiresAt})
	})
	return tok, secret, err
}

func (c *Core) ListTokens(ctx context.Context, u User) ([]Token, error) {
	rows, err := c.q.ListTokens(ctx, u.ID)
	if err != nil {
		return nil, err
	}
	out := make([]Token, len(rows))
	for i, r := range rows {
		out[i] = tokenFrom(r)
	}
	return out, nil
}

func (c *Core) RevokeToken(ctx context.Context, u User, id uuid.UUID) error {
	return c.inTx(ctx, func(q *dbq.Queries) error {
		n, err := q.RevokeToken(ctx, dbq.RevokeTokenParams{ID: id, UserID: u.ID})
		if err != nil {
			return err
		}
		if n == 0 {
			return ErrNotFound
		}
		return WriteAudit(ctx, q, UserActor(u), "token.revoke", id.String(), nil)
	})
}

// UserForToken returns the owner of a valid token and when the token expires. Unknown, revoked
// and expired tokens give ErrNotFound.
func (c *Core) UserForToken(ctx context.Context, secret string) (User, time.Time, error) {
	if !strings.HasPrefix(secret, tokenPrefix) {
		return User{}, time.Time{}, ErrNotFound
	}
	tok, err := c.q.UseToken(ctx, hashToken(secret))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return User{}, time.Time{}, ErrNotFound
		}
		return User{}, time.Time{}, err
	}
	u, err := c.User(ctx, tok.UserID)
	return u, tok.ExpiresAt, err
}

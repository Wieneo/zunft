package core

import (
	"context"
	"fmt"
	"strings"

	"github.com/google/uuid"

	"zunft/internal/db/dbq"
)

// User is a person who logged in through single sign-on.
type User struct {
	ID          uuid.UUID `json:"id"`
	Email       string    `json:"email"`
	DisplayName string    `json:"displayName"`
	Groups      []string  `json:"groups"`
}

func userFrom(u dbq.User) User {
	return User{ID: u.ID, Email: u.Email, DisplayName: u.DisplayName, Groups: u.Groups}
}

// OIDCIdentity is what the identity provider tells us about a person at login.
type OIDCIdentity struct {
	Subject     string
	Email       string
	DisplayName string
	Groups      []string
}

// LoginOIDC creates or updates the user for an SSO login and records the login in the audit
// log, in one transaction.
func (c *Core) LoginOIDC(ctx context.Context, id OIDCIdentity) (User, error) {
	if id.Subject == "" {
		return User{}, fmt.Errorf("the identity provider sent no subject")
	}
	name := strings.TrimSpace(id.DisplayName)
	if name == "" {
		name = id.Email
	}
	if name == "" {
		name = id.Subject
	}
	groups := id.Groups
	if groups == nil {
		groups = []string{}
	}
	var user User
	err := c.inTx(ctx, func(q *dbq.Queries) error {
		row, err := q.UpsertUserByOIDC(ctx, dbq.UpsertUserByOIDCParams{
			OidcSubject: id.Subject, Email: id.Email, DisplayName: name, Groups: groups,
		})
		if err != nil {
			return err
		}
		user = userFrom(row)
		return WriteAudit(ctx, q, UserActor(user), "user.login", "", nil)
	})
	return user, err
}

func (c *Core) User(ctx context.Context, id uuid.UUID) (User, error) {
	row, err := c.q.GetUser(ctx, id)
	if err != nil {
		return User{}, notFound(err)
	}
	return userFrom(row), nil
}

type ctxKey struct{}

// WithUser returns a context carrying the logged-in user.
func WithUser(ctx context.Context, u User) context.Context {
	return context.WithValue(ctx, ctxKey{}, u)
}

// UserFrom returns the logged-in user, if any.
func UserFrom(ctx context.Context) (User, bool) {
	u, ok := ctx.Value(ctxKey{}).(User)
	return u, ok
}

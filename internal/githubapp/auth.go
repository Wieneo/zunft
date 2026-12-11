package githubapp

import (
	"context"
	"errors"

	"github.com/google/uuid"

	"zunft/internal/gitauth"
)

// tokenUser is the user name that goes with an installation token over https.
const tokenUser = "x-access-token"

// Lookup is the credential for fetching a repository: the App's read-only token where the App is
// installed on it, else fallback's (its source's token, or the one for repositories added by
// hand). A nil App is just fallback.
func (a *App) Lookup(remote func(ctx context.Context, id uuid.UUID) (string, error), fallback gitauth.Lookup) gitauth.Lookup {
	if a == nil {
		return fallback
	}
	return func(ctx context.Context, id uuid.UUID) (gitauth.Credential, error) {
		if raw, err := remote(ctx, id); err == nil {
			if r, ok := a.Covers(raw); ok {
				tok, err := a.Token(ctx, r, false)
				if err == nil {
					return gitauth.Credential{Username: tokenUser, Token: tok}, nil
				}
				if !errors.Is(err, ErrNotInstalled) {
					return gitauth.Credential{}, err
				}
			}
		}
		if fallback == nil {
			return gitauth.Credential{}, nil
		}
		return fallback(ctx, id)
	}
}

// PushCredential is the credential for pushing to a repository the App is installed on: a token
// that can write. Only the outbox asks for it, after an ack.
func (a *App) PushCredential(ctx context.Context, r Repo) (gitauth.Credential, error) {
	tok, err := a.Token(ctx, r, true)
	if err != nil {
		return gitauth.Credential{}, err
	}
	return gitauth.Credential{Username: tokenUser, Token: tok}, nil
}

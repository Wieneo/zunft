// Package gitauth is how Zunft authenticates to repositories' remotes: each repository with its
// source's token (a GitHub organisation, a GitLab group), or its own when it was added by hand.
// Only the worker uses these; runs never see them.
package gitauth

import (
	"context"
	"encoding/base64"

	"github.com/google/uuid"
)

// Credential is what fetching a repository over https needs. An empty Token means none:
// public repositories.
type Credential struct {
	Username string
	Token    string
}

// Header is the credential as a git http.extraHeader, "" without a token.
func (c Credential) Header() string {
	if c.Token == "" {
		return ""
	}
	return "Authorization: Basic " + base64.StdEncoding.EncodeToString([]byte(c.Username+":"+c.Token))
}

// Lookup returns the credential for a repository.
type Lookup func(ctx context.Context, repo uuid.UUID) (Credential, error)

// Static is the same credential for every repository.
func Static(c Credential) Lookup {
	return func(context.Context, uuid.UUID) (Credential, error) { return c, nil }
}

// HeaderFor is the header for a repository, "" if there's no credential or it can't be read.
func HeaderFor(ctx context.Context, l Lookup, repo uuid.UUID) string {
	if l == nil {
		return ""
	}
	c, err := l(ctx, repo)
	if err != nil {
		return ""
	}
	return c.Header()
}

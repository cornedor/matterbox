package gitlab

import (
	"context"
	"net/http"
	"time"

	"matterbox/internal/forge"
)

// Whoami asks who the token belongs to, and what it may do.
func (c *Client) Whoami(ctx context.Context) (forge.Account, error) {
	var user struct {
		Username string `json:"username"`
		Name     string `json:"name"`
	}
	if err := c.rest.Do(ctx, http.MethodGet, "/user", "your account", nil, &user); err != nil {
		return forge.Account{}, err
	}
	a := forge.Account{Login: user.Username, Name: user.Name}
	var token struct {
		Scopes    []string `json:"scopes"`
		ExpiresAt string   `json:"expires_at"`
	}
	// Only a personal access token can describe itself; glab's sign-in can't.
	if c.rest.Do(ctx, http.MethodGet, "/personal_access_tokens/self", "the token", nil, &token) == nil {
		a.Scopes = token.Scopes
		a.Expires, _ = time.Parse(time.DateOnly, token.ExpiresAt)
	}
	return a, nil
}

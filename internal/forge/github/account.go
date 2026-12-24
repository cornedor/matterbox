package github

import (
	"context"
	"net/http"

	"matterbox/internal/forge"
)

// Whoami asks who the token belongs to.
func (c *Client) Whoami(ctx context.Context) (forge.Account, error) {
	var user struct {
		Login string `json:"login"`
		Name  string `json:"name"`
	}
	err := c.rest.Do(ctx, http.MethodGet, "/user", "your account", nil, &user)
	return forge.Account{Login: user.Login, Name: user.Name}, err
}

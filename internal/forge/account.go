package forge

import "time"

// Account is who a token signs in as, for checking a connection.
type Account struct {
	Login, Name string
	// Scopes are what the token may do; nil when the forge doesn't say.
	Scopes []string
	// Expires is when the token stops working; zero when unknown or never.
	Expires time.Time
}

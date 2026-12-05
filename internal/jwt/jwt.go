// Package jwt reads claims from tokens the servers issued to us. Nothing is
// verified: the values only help decide when to refresh.
package jwt

import (
	"encoding/base64"
	"encoding/json"
	"strings"
	"time"
)

func claims(token string) map[string]any {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return nil
	}
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(parts[1], "="))
	if err != nil {
		return nil
	}
	var m map[string]any
	if json.Unmarshal(raw, &m) != nil {
		return nil
	}
	return m
}

// Expiry returns the token's exp claim.
func Expiry(token string) (time.Time, bool) {
	exp, ok := claims(token)["exp"].(float64)
	if !ok || exp <= 0 {
		return time.Time{}, false
	}
	return time.Unix(int64(exp), 0), true
}

// ExpiresWithin reports whether the token is known to expire within d.
// A token without a readable expiry is assumed to be still valid.
func ExpiresWithin(token string, d time.Duration) bool {
	exp, ok := Expiry(token)
	return ok && time.Until(exp) < d
}

// String returns a string claim, or "".
func String(token, claim string) string {
	s, _ := claims(token)[claim].(string)
	return s
}

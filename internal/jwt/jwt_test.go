package jwt

import (
	"encoding/base64"
	"fmt"
	"strings"
	"testing"
	"time"
)

// token builds an unsigned token around a JSON payload.
func token(payload string) string {
	return "e30." + base64.RawURLEncoding.EncodeToString([]byte(payload)) + ".sig"
}

func TestExpiry(t *testing.T) {
	got, ok := Expiry(token(`{"exp":1765000000}`))
	if !ok || !got.Equal(time.Unix(1765000000, 0)) {
		t.Errorf("Expiry = %v, %v", got, ok)
	}
	// some servers pad the payload
	padded := "e30." + base64.URLEncoding.EncodeToString([]byte(`{"exp":1765000000,"a":12}`)) + ".sig"
	if !strings.Contains(padded, "=") {
		t.Fatal("the test token is not padded")
	}
	if got, ok := Expiry(padded); !ok || got.Unix() != 1765000000 {
		t.Errorf("Expiry of a padded token = %v, %v", got, ok)
	}
}

func TestUnreadableTokensHaveNoExpiry(t *testing.T) {
	for name, tok := range map[string]string{
		"empty":            "",
		"two parts":        "e30.e30",
		"four parts":       "e30.e30.sig.more",
		"not base64":       "e30.!!!.sig",
		"not JSON":         token("exp"),
		"not an object":    token(`[1]`),
		"no exp":           token(`{"sub":"me"}`),
		"exp as a string":  token(`{"exp":"1765000000"}`),
		"exp zero":         token(`{"exp":0}`),
		"exp before epoch": token(`{"exp":-5}`),
	} {
		if got, ok := Expiry(tok); ok {
			t.Errorf("%s: Expiry = %v, want none", name, got)
		}
		// without a readable expiry, the token is taken to be still valid
		if ExpiresWithin(tok, 24*time.Hour) {
			t.Errorf("%s: reported as expiring", name)
		}
	}
}

func TestExpiresWithin(t *testing.T) {
	at := func(d time.Duration) string {
		return token(fmt.Sprintf(`{"exp":%d}`, time.Now().Add(d).Unix()))
	}
	if !ExpiresWithin(at(-time.Minute), 0) {
		t.Error("an expired token is not reported as expired")
	}
	if ExpiresWithin(at(time.Hour), 0) {
		t.Error("a token valid for an hour is reported as expired")
	}
	if !ExpiresWithin(at(10*time.Minute), 15*time.Minute) {
		t.Error("a token with 10 minutes left does not expire within 15")
	}
	if ExpiresWithin(at(time.Hour), 15*time.Minute) {
		t.Error("a token with an hour left expires within 15 minutes")
	}
}

func TestString(t *testing.T) {
	tok := token(`{"client_id":"APP","exp":1765000000}`)
	if got := String(tok, "client_id"); got != "APP" {
		t.Errorf("client_id = %q", got)
	}
	for name, got := range map[string]string{
		"missing claim":    String(tok, "sub"),
		"claim not a text": String(tok, "exp"),
		"unreadable token": String("nope", "client_id"),
	} {
		if got != "" {
			t.Errorf("%s: %q, want nothing", name, got)
		}
	}
}

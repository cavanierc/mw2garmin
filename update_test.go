package main

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestNewer(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{
		{"0.4.0", "0.3.0", true},
		{"0.10.0", "0.9.9", true},
		{"1.0.0", "0.99.99", true},
		{"0.3.1", "0.3.0", true},
		{"0.3.0", "0.3.0", false},
		{"0.2.9", "0.3.0", false},
		{"0.4", "0.3.0", false},
		{"0.4.0-rc1", "0.3.0", false},
		{"", "0.3.0", false},
		{"+1.0.0", "0.3.0", false},
		{"1.-0.3", "0.3.0", false},
		{"01.2.3", "0.3.0", false},
		{"v1.2.3", "0.3.0", false},
		{"1.2.3.4", "0.3.0", false},
		{"1.0.0", "pas une version", false},
	} {
		if got := newer(c.a, c.b); got != c.want {
			t.Errorf("newer(%q, %q) = %v", c.a, c.b, got)
		}
	}
	// otherwise no published version would ever be seen as newer
	if _, ok := parseVersion(version); !ok {
		t.Errorf("the version of this program, %q, cannot be compared", version)
	}
}

func TestLatestVersion(t *testing.T) {
	body, status := `{"tag_name":"v1.2.3","name":"mw2garmin v1.2.3"}`, http.StatusOK
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("User-Agent") != "mw2garmin/"+version || r.Header.Get("Authorization") != "" || r.URL.RawQuery != "" {
			t.Errorf("unexpected request: %v %v", r.URL, r.Header)
		}
		w.WriteHeader(status)
		io.WriteString(w, body)
	}))
	defer srv.Close()

	if v, err := latestVersion(context.Background(), srv.Client(), srv.URL); err != nil || v != "1.2.3" {
		t.Fatalf("latest: %q %v", v, err)
	}
	body = `{"tag_name":"nightly"}`
	if v, err := latestVersion(context.Background(), srv.Client(), srv.URL); err == nil {
		t.Fatalf("an unreadable tag must be an error, got %q", v)
	}
	status = http.StatusForbidden // GitHub's answer once its rate limit is reached
	if _, err := latestVersion(context.Background(), srv.Client(), srv.URL); err == nil {
		t.Fatal("an HTTP error must be reported")
	}
}

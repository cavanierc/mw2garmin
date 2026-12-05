package mywhoosh

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

var fakeFIT = append([]byte{14, 0x20, 0, 0, 0, 0, 0, 0, '.', 'F', 'I', 'T', 0, 0}, 0, 0)

type fakeServer struct {
	*httptest.Server
	logins   []map[string]any
	trusted  bool
	access   string
	refreshs int
	fileAuth string // Authorization header received by the file host
}

func newFake(t *testing.T) (*fakeServer, *Client) {
	f := &fakeServer{access: "access-1"}
	mux := http.NewServeMux()
	mux.HandleFunc("/login", func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		json.NewDecoder(r.Body).Decode(&body)
		f.logins = append(f.logins, body)
		switch {
		case body["Password"] != "secret":
			io.WriteString(w, `{"Success":false,"Message":"Invalid email or password."}`)
		case !f.trusted:
			io.WriteString(w, `{"Success":false,"LoginType":6,"Message":"Device trust verification required."}`)
		default:
			io.WriteString(w, `{"Success":true,"AccessToken":"access-1","RefreshToken":"refresh-1","WhooshId":12345,"LoginType":1}`)
		}
	})
	mux.HandleFunc("/refresh", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer refresh-1" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		f.refreshs++
		f.access = "access-2"
		io.WriteString(w, `{"AccessToken":"access-2","RefreshToken":"refresh-2"}`)
	})
	authed := func(h http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Authorization") != "Bearer "+f.access {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			h(w, r)
		}
	}
	mux.HandleFunc("/profile/activities", authed(func(w http.ResponseWriter, r *http.Request) {
		var body struct{ Page int }
		json.NewDecoder(r.Body).Decode(&body)
		pages := map[int]string{
			1: `{"id":"r3","title":"Build the Rhythm","startDatetime":"2026-12-05T10:04:22.000Z","rideDuration":"00:29:05.000","distance":5.32,"activityFileId":"f3"},
			    {"id":2,"title":"Old one","date":1795000000.5,"rideDuration":"01:00:00.000","activityFileId":77}`,
			2: `{"id":"r1","title":"Ancient","startDatetime":"2026-01-01T08:00:00.000Z","activityFileId":"f1"}`,
		}
		io.WriteString(w, `{"data":{"results":[`+pages[body.Page]+`],"totalPages":2}}`)
	}))
	mux.HandleFunc("/profile/download-activity-file", authed(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		json.NewDecoder(r.Body).Decode(&body)
		json.NewEncoder(w).Encode(map[string]any{"data": f.URL + "/file/" + body["fileId"].(string) + "?sig=x"})
	}))
	mux.HandleFunc("/file/", func(w http.ResponseWriter, r *http.Request) {
		f.fileAuth = r.Header.Get("Authorization")
		gz := gzip.NewWriter(w)
		gz.Write(fakeFIT)
		gz.Close()
	})
	f.Server = httptest.NewTLSServer(mux)
	t.Cleanup(f.Close)
	c := New("11111111-2222-4333-8444-555555555555", f.Client())
	c.LoginURL, c.RefreshURL, c.ProfileURL = f.URL+"/login", f.URL+"/refresh", f.URL+"/profile/"
	return f, c
}

func TestLoginDeviceTrustThenSuccess(t *testing.T) {
	f, c := newFake(t)
	var saved []Tokens
	c.Save = func(tk Tokens) error { saved = append(saved, tk); return nil }
	ctx := context.Background()

	if err := c.Login(ctx, "me@example.org", "wrong"); err == nil || !strings.Contains(err.Error(), "Invalid email or password") {
		t.Fatalf("wrong password: %v", err)
	}
	if err := c.Login(ctx, "me@example.org", "secret"); !errors.Is(err, ErrDeviceTrust) {
		t.Fatalf("untrusted device: %v", err)
	}
	f.trusted = true
	if err := c.Login(ctx, "me@example.org", "secret"); err != nil {
		t.Fatal(err)
	}
	if len(saved) != 1 || saved[0] != (Tokens{"access-1", "refresh-1", "12345"}) {
		t.Fatalf("saved tokens: %+v", saved)
	}
	// the same device ID every time, a fresh correlation ID each time
	if f.logins[1]["DeviceId"] != c.DeviceID || f.logins[2]["DeviceId"] != c.DeviceID {
		t.Fatal("device ID changed between logins")
	}
	if f.logins[1]["CorrelationId"] == f.logins[2]["CorrelationId"] {
		t.Fatal("correlation ID reused")
	}
	data, _ := json.Marshal(saved)
	if bytes.Contains(data, []byte("secret")) {
		t.Fatal("password reached the token store")
	}
}

func TestRidesAndDownload(t *testing.T) {
	f, c := newFake(t)
	c.Tokens = Tokens{AccessToken: "access-1", RefreshToken: "refresh-1"}
	ctx := context.Background()

	rides, err := c.Rides(ctx, time.Date(2026, 11, 28, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	if len(rides) != 1 || rides[0].ID != "r3" || rides[0].Title != "Build the Rhythm" {
		t.Fatalf("rides: %+v", rides)
	}
	r := rides[0]
	if !r.Start.Equal(time.Date(2026, 12, 5, 10, 4, 22, 0, time.UTC)) || r.Duration != 29*time.Minute+5*time.Second || r.DistanceKm != 5.32 {
		t.Fatalf("ride fields: %+v", r)
	}
	all, err := c.Rides(ctx, time.Time{})
	if err != nil || len(all) != 3 || all[1].ID != "2" {
		t.Fatalf("all rides: %v %+v", err, all)
	}

	data, err := c.Download(ctx, r)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(data, fakeFIT) {
		t.Fatal("download was not unwrapped to the FIT file")
	}
	if f.fileAuth != "" {
		t.Fatal("account token sent to the pre-signed file link")
	}
}

func TestExpiredSessionIsRefreshedOnce(t *testing.T) {
	f, c := newFake(t)
	f.access = "access-other" // the cached token is no longer accepted
	c.Tokens = Tokens{AccessToken: "access-1", RefreshToken: "refresh-1"}
	saved := 0
	c.Save = func(Tokens) error { saved++; return nil }
	if _, err := c.Rides(context.Background(), time.Time{}); err != nil {
		t.Fatal(err)
	}
	if f.refreshs != 1 || saved != 1 || c.Tokens.AccessToken != "access-2" || c.Tokens.RefreshToken != "refresh-2" {
		t.Fatalf("refreshs=%d saved=%d tokens=%+v", f.refreshs, saved, c.Tokens)
	}

	c.Tokens = Tokens{AccessToken: "stale", RefreshToken: "stale"}
	if _, err := c.Rides(context.Background(), time.Time{}); !errors.Is(err, ErrAuth) {
		t.Fatalf("dead session: %v", err)
	}
}

func TestUnwrapRejectsNonFIT(t *testing.T) {
	for _, in := range []string{"", "<html>nope</html>", `{"error":"x"}`, `<?xml version="1.0"?><gpx></gpx>`} {
		if _, err := Unwrap([]byte(in)); err == nil {
			t.Errorf("%q accepted", in)
		}
	}
}

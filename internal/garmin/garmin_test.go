package garmin

import (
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

type fake struct {
	*httptest.Server
	mfa        bool
	access     string
	exchanges  []string // client IDs tried at the token endpoint
	refreshes  int
	uploads    []string // "path|part content type|NK header"
	uploadCode int
	uploadBody string
	deletes    int
	renames    []string
	devices    string // body of the device list
	primary    string // body of the primary training device answer, "" for an error
}

func newFake(t *testing.T) (*fake, *Client) {
	f := &fake{access: "tok-1", uploadCode: 201,
		uploadBody: `{"detailedImportResult":{"successes":[{"internalId":4242}],"failures":[]}}`}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /mobile/sso/en_US/sign-in", func(w http.ResponseWriter, r *http.Request) {
		http.SetCookie(w, &http.Cookie{Name: "SESSION", Value: "s1", Path: "/"})
		io.WriteString(w, "<html></html>")
	})
	sso := func(h func(body map[string]any) string) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if ck, err := r.Cookie("SESSION"); err != nil || ck.Value != "s1" || !strings.Contains(r.Referer(), "/mobile/sso/en_US/sign-in?clientId=GCM_IOS_DARK") {
				w.WriteHeader(http.StatusTooManyRequests) // what Garmin answers without the page's cookies
				return
			}
			var body map[string]any
			json.NewDecoder(r.Body).Decode(&body)
			io.WriteString(w, h(body))
		}
	}
	mux.HandleFunc("POST /mobile/api/login", sso(func(b map[string]any) string {
		switch {
		case b["password"] != "secret":
			return `{"responseStatus":{"type":"INVALID_USERNAME_PASSWORD"}}`
		case f.mfa:
			return `{"responseStatus":{"type":"MFA_REQUIRED"},"customerMfaInfo":{"mfaLastMethodUsed":"sms"}}`
		}
		return `{"responseStatus":{"type":"SUCCESSFUL"},"serviceTicketId":"ST-direct"}`
	}))
	mux.HandleFunc("POST /mobile/api/mfa/verifyCode", sso(func(b map[string]any) string {
		if b["mfaVerificationCode"] != "123456" || b["mfaMethod"] != "sms" {
			return `{"responseStatus":{"type":"MFA_CODE_INVALID"}}`
		}
		return `{"responseStatus":{"type":"SUCCESSFUL"},"serviceTicketId":"ST-mfa"}`
	}))
	mux.HandleFunc("POST /token", func(w http.ResponseWriter, r *http.Request) {
		r.ParseForm()
		id, _, _ := r.BasicAuth()
		if r.Form.Get("grant_type") == "refresh_token" {
			if r.Form.Get("refresh_token") != "ref-1" {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			f.refreshes++
			f.access = "tok-2"
			io.WriteString(w, `{"access_token":"tok-2","refresh_token":"ref-2"}`)
			return
		}
		f.exchanges = append(f.exchanges, id)
		if id != diClientIDs[1] || !strings.HasPrefix(r.Form.Get("service_ticket"), "ST-") || r.Form.Get("service_url") != serviceURL {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		io.WriteString(w, `{"access_token":"tok-1","refresh_token":"ref-1"}`)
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
	mux.HandleFunc("GET /activitylist-service/activities/search/activities", authed(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("startDate") != "2026-12-04" || r.URL.Query().Get("endDate") != "2026-12-06" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		io.WriteString(w, `[{"activityId":25281708212,"activityName":"Course","startTimeGMT":"2026-12-05 17:20:42","duration":3017.189,"activityType":{"typeKey":"running"}}]`)
	}))
	upload := authed(func(w http.ResponseWriter, r *http.Request) {
		file, header, err := r.FormFile("file")
		if err != nil || header.Filename != "ride.fit" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		content, _ := io.ReadAll(file)
		f.uploads = append(f.uploads, r.URL.Path+"|"+header.Header.Get("Content-Type")+"|"+r.Header.Get("NK")+"|"+string(content))
		w.WriteHeader(f.uploadCode)
		io.WriteString(w, f.uploadBody)
	})
	mux.HandleFunc("POST /upload-service/upload", upload)
	mux.HandleFunc("POST /upload-service/upload/fit", upload)
	mux.HandleFunc("PUT /activity-service/activity/{id}", authed(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]string
		json.NewDecoder(r.Body).Decode(&body)
		f.renames = append(f.renames, r.PathValue("id")+"|"+body["activityId"]+"|"+body["activityName"])
		w.WriteHeader(http.StatusNoContent)
	}))
	mux.HandleFunc("GET /device-service/deviceregistration/devices", authed(func(w http.ResponseWriter, r *http.Request) {
		if f.devices == "" {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		io.WriteString(w, f.devices)
	}))
	mux.HandleFunc("GET /web-gateway/device-info/primary-training-device", authed(func(w http.ResponseWriter, r *http.Request) {
		if f.primary == "" {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		io.WriteString(w, f.primary)
	}))
	mux.HandleFunc("DELETE /", func(http.ResponseWriter, *http.Request) { f.deletes++ })
	f.Server = httptest.NewTLSServer(mux)
	t.Cleanup(f.Close)
	c := New(f.Client())
	c.SSO, c.DIAuth, c.API = f.URL, f.URL+"/token", f.URL
	return f, c
}

func TestLoginWithVerificationCode(t *testing.T) {
	f, c := newFake(t)
	f.mfa = true
	var saved []Tokens
	c.Save = func(tk Tokens) error { saved = append(saved, tk); return nil }
	ctx := context.Background()

	l, err := c.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := l.Submit(ctx, "me@example.org", "wrong"); !errors.Is(err, ErrBadCredentials) {
		t.Fatalf("wrong password: %v", err)
	}
	needCode, err := l.Submit(ctx, "me@example.org", "secret")
	if err != nil || !needCode || l.MFAMethod != "sms" {
		t.Fatalf("submit: needCode=%v method=%q err=%v", needCode, l.MFAMethod, err)
	}
	if len(saved) != 0 {
		t.Fatal("tokens issued before the verification code")
	}
	if err := l.Verify(ctx, "000000"); !errors.Is(err, ErrBadCode) {
		t.Fatalf("wrong code: %v", err)
	}
	if err := l.Verify(ctx, " 123456 "); err != nil {
		t.Fatal(err)
	}
	want := Tokens{Access: "tok-1", Refresh: "ref-1", ClientID: diClientIDs[1]}
	if len(saved) != 1 || saved[0] != want {
		t.Fatalf("saved: %+v", saved)
	}
	if len(f.exchanges) != 2 || f.exchanges[0] != diClientIDs[0] {
		t.Fatalf("client IDs tried: %v", f.exchanges)
	}
	data, _ := json.Marshal(saved)
	if strings.Contains(string(data), "secret") {
		t.Fatal("password reached the token store")
	}
}

func TestLoginWithoutSignInPageIsReportedAsBlocked(t *testing.T) {
	_, c := newFake(t)
	l := &Login{c: c, http: c.HTTP} // no cookies: the fake answers 429 like Garmin
	if _, err := l.Submit(context.Background(), "me@example.org", "secret"); !errors.Is(err, ErrBlocked) {
		t.Fatalf("got %v", err)
	}
}

func TestActivitiesAndRefresh(t *testing.T) {
	f, c := newFake(t)
	f.access = "tok-other" // cached access token no longer valid
	c.Tokens = Tokens{Access: "tok-1", Refresh: "ref-1", ClientID: "X"}
	day := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	acts, err := c.Activities(context.Background(), day.AddDate(0, 0, -1), day.AddDate(0, 0, 1))
	if err != nil {
		t.Fatal(err)
	}
	if f.refreshes != 1 || c.Tokens.Access != "tok-2" || c.Tokens.Refresh != "ref-2" {
		t.Fatalf("refreshes=%d tokens=%+v", f.refreshes, c.Tokens)
	}
	a := acts[0]
	if len(acts) != 1 || a.ID != 25281708212 || a.Type != "running" || a.Duration.Round(time.Second) != 3017*time.Second ||
		!a.Start.Equal(time.Date(2026, 12, 5, 17, 20, 42, 0, time.UTC)) {
		t.Fatalf("activities: %+v", acts)
	}
}

func TestRename(t *testing.T) {
	f, c := newFake(t)
	c.Tokens = Tokens{Access: "tok-1", Refresh: "ref-1", ClientID: "X"}
	if err := c.Rename(context.Background(), 4242, "MyWhoosh - Build the Rhythm"); err != nil {
		t.Fatal(err)
	}
	if len(f.renames) != 1 || f.renames[0] != "4242|4242|MyWhoosh - Build the Rhythm" {
		t.Fatalf("renames: %q", f.renames)
	}
	c.Tokens = Tokens{Access: "dead", Refresh: "dead", ClientID: "X"}
	if err := c.Rename(context.Background(), 4242, "x"); !errors.Is(err, ErrAuth) {
		t.Fatalf("dead session: %v", err)
	}
}

func TestUploadOutcomes(t *testing.T) {
	f, c := newFake(t)
	c.Tokens = Tokens{Access: "tok-1", Refresh: "ref-1", ClientID: "X"}
	ctx := context.Background()

	res, err := c.Upload(ctx, "ride.fit", []byte("FITDATA"), ModeClassic)
	if err != nil || res.Status != Created || res.ActivityID != 4242 {
		t.Fatalf("classic: %+v %v", res, err)
	}
	if f.uploads[0] != "/upload-service/upload|application/octet-stream||FITDATA" {
		t.Fatalf("classic request: %q", f.uploads[0])
	}

	res, err = c.Upload(ctx, "ride.fit", []byte("FITDATA"), ModeImport)
	if err != nil || res.Status != Created {
		t.Fatalf("import: %+v %v", res, err)
	}
	if f.uploads[1] != "/upload-service/upload/fit|application/octet-stream|NT|FITDATA" {
		t.Fatalf("import request: %q", f.uploads[1])
	}

	f.uploadCode = 409
	f.uploadBody = `{"detailedImportResult":{"successes":[],"failures":[{"internalId":777,"messages":[{"code":202,"content":"Duplicate Activity."}]}]}}`
	res, err = c.Upload(ctx, "ride.fit", []byte("FITDATA"), ModeClassic)
	if err != nil || res.Status != Duplicate || res.ActivityID != 777 {
		t.Fatalf("duplicate: %+v %v", res, err)
	}

	f.uploadCode, f.uploadBody = 202, `{"detailedImportResult":{"uploadId":1,"successes":[],"failures":[]}}`
	if res, err = c.Upload(ctx, "ride.fit", []byte("FITDATA"), ModeClassic); err != nil || res.Status != Pending {
		t.Fatalf("pending: %+v %v", res, err)
	}

	f.uploadCode, f.uploadBody = 400, `{"detailedImportResult":{"successes":[],"failures":[{"messages":[{"code":204,"content":"Invalid file."}]}]}}`
	if res, err = c.Upload(ctx, "ride.fit", []byte("FITDATA"), ModeClassic); err != nil || res.Status != Rejected || res.Message != "Invalid file." {
		t.Fatalf("rejected: %+v %v", res, err)
	}

	f.uploadCode, f.uploadBody = 502, `Bad Gateway`
	if _, err = c.Upload(ctx, "ride.fit", []byte("FITDATA"), ModeClassic); err == nil {
		t.Fatal("a 502 must be reported as an unknown outcome")
	}

	// a dead session refuses the upload without sending the file twice
	sent := len(f.uploads)
	c.Tokens = Tokens{Access: "dead", Refresh: "dead", ClientID: "X"}
	if res, err = c.Upload(ctx, "ride.fit", []byte("FITDATA"), ModeClassic); err != nil || res.Status != Rejected {
		t.Fatalf("dead session: %+v %v", res, err)
	}
	if len(f.uploads) != sent || f.deletes != 0 {
		t.Fatalf("uploads=%d (want %d) deletes=%d", len(f.uploads), sent, f.deletes)
	}
}

func TestDevices(t *testing.T) {
	f, c := newFake(t)
	c.Tokens = Tokens{Access: "tok-1", Refresh: "ref-1", ClientID: "X"}
	if _, err := c.Devices(context.Background()); err == nil || !strings.Contains(err.Error(), "HTTP 500") {
		t.Fatalf("a refused device list must be an error: %v", err)
	}
	f.devices = `{"message":"pas une liste"}`
	if _, err := c.Devices(context.Background()); err == nil || !strings.Contains(err.Error(), "illisible") {
		t.Fatalf("an unreadable device list must be an error: %v", err)
	}
	f.devices = `[
		{"deviceId":11,"productDisplayName":"Forerunner 255","partNumber":"006-B3992-00","serialNumber":"SERIAL-A",
		 "currentFirmwareVersionMajor":27,"currentFirmwareVersionMinor":9,"aerobicTrainingEffectCapable":true},
		{"deviceId":12,"productDisplayName":"Index S2","partNumber":"006-B3305-00","aerobicTrainingEffectCapable":false},
		{"deviceId":13,"productDisplayName":"Forerunner 965","partNumber":"006-B4315-00","serialNumber":"SERIAL-B",
		 "currentFirmwareVersionMajor":29,"currentFirmwareVersionMinor":52,"aerobicTrainingEffectCapable":true},
		{"deviceId":14,"productDisplayName":"Forerunner 965","partNumber":"006-B4315-00",
		 "currentFirmwareVersionMajor":29,"currentFirmwareVersionMinor":52,"aerobicTrainingEffectCapable":true},
		{"deviceId":15,"displayName":"Edge sans version","partNumber":"006-B4062-00"},
		{"deviceId":16,"productDisplayName":"Sans référence","partNumber":"","aerobicTrainingEffectCapable":true},
		{"deviceId":17,"productDisplayName":"Autre référence","partNumber":"010-02809-11","aerobicTrainingEffectCapable":true}]`
	want := []Device{
		{Name: "Forerunner 255", Product: 3992, Software: 2709},
		{Name: "Forerunner 965", Product: 4315, Software: 2952},
		{Name: "Edge sans version", Product: 4062},
	}
	check := func(want []Device) {
		t.Helper()
		got, err := c.Devices(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != len(want) {
			t.Fatalf("devices: %+v", got)
		}
		for i := range want {
			if got[i] != want[i] {
				t.Fatalf("device %d: %+v, want %+v", i, got[i], want[i])
			}
		}
	}
	check(want) // the primary device is unknown: the account's order is kept

	f.primary = `{"PrimaryTrainingDevice":{"deviceId":14},"RegisteredDevices":[]}`
	check([]Device{
		{Name: "Forerunner 965", Product: 4315, Software: 2952, Primary: true},
		{Name: "Forerunner 255", Product: 3992, Software: 2709},
		{Name: "Edge sans version", Product: 4062},
	})
}

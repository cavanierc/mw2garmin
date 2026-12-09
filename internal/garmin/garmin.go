// Package garmin talks to the (unofficial) Garmin Connect API the mobile app
// uses: sign-in with the account's two-step verification, activity list and
// activity upload and renaming. It contains no request that deletes anything.
package garmin

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strconv"
	"strings"
	"time"

	"mw2garmin/internal/i18n"
	"mw2garmin/internal/jwt"
)

const (
	defaultSSO    = "https://sso.garmin.com"
	defaultDIAuth = "https://diauth.garmin.com/di-oauth2-service/oauth/token"
	defaultAPI    = "https://connectapi.garmin.com"

	ssoClientID = "GCM_IOS_DARK"
	serviceURL  = "https://mobile.integration.garmin.com/gcm/ios"
	signInUA    = "Mozilla/5.0 (iPhone; CPU iPhone OS 18_7 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Mobile/15E148"
	grantTicket = "https://connectapi.garmin.com/di-oauth2-service/oauth/grant/service_ticket"
)

var diClientIDs = []string{
	"GARMIN_CONNECT_MOBILE_ANDROID_DI_2025Q2",
	"GARMIN_CONNECT_MOBILE_ANDROID_DI_2024Q4",
	"GARMIN_CONNECT_MOBILE_ANDROID_DI",
	"GARMIN_CONNECT_MOBILE_IOS_DI",
}

var (
	ErrAuth           = i18n.Error("session Garmin absente ou expirée : lance « mw2garmin login garmin »")
	ErrBadCredentials = i18n.Error("identifiant ou mot de passe refusé par Garmin")
	ErrBadCode        = i18n.Error("code de vérification refusé par Garmin")
	// ErrBlocked covers rate limits and bot checks. They are reported, never worked around.
	ErrBlocked = i18n.Error("Garmin a bloqué ou limité cette connexion")
)

// Tokens is the cached session, in the layout the garminconnect library uses.
type Tokens struct {
	Access   string `json:"di_token"`
	Refresh  string `json:"di_refresh_token"`
	ClientID string `json:"di_client_id"`
}

type Client struct {
	HTTP   *http.Client
	SSO    string
	DIAuth string
	API    string
	Tokens Tokens
	Save   func(Tokens) error // called whenever the tokens change
}

func New(httpClient *http.Client) *Client {
	return &Client{HTTP: httpClient, SSO: defaultSSO, DIAuth: defaultDIAuth, API: defaultAPI}
}

func appHeaders(h http.Header) {
	h.Set("User-Agent", "GCM-Android-5.23")
	h.Set("X-Garmin-User-Agent", "com.garmin.android.apps.connectmobile/5.23; ; Google/sdk_gphone64_arm64/google; Android/33; Dalvik/2.1.0")
	h.Set("X-Garmin-Paired-App-Version", "10861")
	h.Set("X-Garmin-Client-Platform", "Android")
	h.Set("X-App-Ver", "10861")
	h.Set("X-Lang", "en")
	h.Set("X-GCExperience", "GC5")
	h.Set("Accept-Language", "en-US,en;q=0.9")
}

func (c *Client) store(t Tokens) error {
	c.Tokens = t
	if c.Save == nil {
		return nil
	}
	return c.Save(t)
}

// SignInURL is the page a login session starts from.
func (c *Client) SignInURL() string {
	return c.SSO + "/mobile/sso/en_US/sign-in?" + url.Values{"clientId": {ssoClientID}, "service": {serviceURL}}.Encode()
}

// Login is one sign-in attempt: Begin, Submit, then Verify if a code is asked.
type Login struct {
	c         *Client
	http      *http.Client
	MFAMethod string // how Garmin sent the code ("email", "sms"...), set when Submit asks for one
}

// Begin opens the sign-in page, which sets the cookies the next steps need.
func (c *Client) Begin(ctx context.Context) (*Login, error) {
	jar, _ := cookiejar.New(nil)
	l := &Login{c: c, http: &http.Client{Transport: c.HTTP.Transport, Timeout: c.HTTP.Timeout, Jar: jar}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.SignInURL(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", signInUA)
	req.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8")
	req.Header.Set("Accept-Language", "en-US,en;q=0.9")
	resp, err := l.http.Do(req)
	if err != nil {
		return nil, i18n.Errorf("Garmin injoignable : %w", err)
	}
	defer resp.Body.Close()
	io.Copy(io.Discard, io.LimitReader(resp.Body, 4<<20))
	if err := blocked(resp.StatusCode); err != nil {
		return nil, err
	}
	if resp.StatusCode/100 != 2 {
		return nil, i18n.Errorf("page de connexion Garmin : HTTP %d", resp.StatusCode)
	}
	return l, nil
}

func blocked(status int) error {
	switch status {
	case 403, 427, 429:
		return i18n.Errorf("%w (HTTP %d)", ErrBlocked, status)
	}
	return nil
}

type ssoResponse struct {
	ResponseStatus struct {
		Type    string `json:"type"`
		Message string `json:"message"`
	} `json:"responseStatus"`
	ServiceTicketID string `json:"serviceTicketId"`
	CustomerMFAInfo struct {
		LastMethod string `json:"mfaLastMethodUsed"`
	} `json:"customerMfaInfo"`
	Error struct {
		StatusCode string `json:"status-code"`
	} `json:"error"`
}

func (l *Login) post(ctx context.Context, path string, payload any) (*ssoResponse, error) {
	data, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	query := url.Values{"clientId": {ssoClientID}, "locale": {"en-US"}, "service": {serviceURL}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, l.c.SSO+path+"?"+query.Encode(), bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", signInUA)
	req.Header.Set("Accept", "application/json, text/plain, */*")
	req.Header.Set("Accept-Language", "en-US,en;q=0.9")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", l.c.SSO)
	req.Header.Set("Referer", l.c.SignInURL())
	resp, err := l.http.Do(req)
	if err != nil {
		return nil, i18n.Errorf("Garmin injoignable : %w", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, i18n.Errorf("réponse Garmin interrompue : %w", err)
	}
	if err := blocked(resp.StatusCode); err != nil {
		return nil, err
	}
	var r ssoResponse
	if json.Unmarshal(raw, &r) != nil {
		return nil, i18n.Errorf("réponse inattendue de Garmin (HTTP %d, pas du JSON)", resp.StatusCode)
	}
	if r.Error.StatusCode == "429" {
		return nil, i18n.Errorf("%w (limite de débit)", ErrBlocked)
	}
	if r.ResponseStatus.Type == "CAPTCHA_REQUIRED" {
		return nil, i18n.Errorf("%w (Garmin demande un CAPTCHA)", ErrBlocked)
	}
	return &r, nil
}

// Submit sends the credentials. needCode is true when Garmin then expects
// the verification code it just sent; call Verify with it.
func (l *Login) Submit(ctx context.Context, username, password string) (needCode bool, err error) {
	r, err := l.post(ctx, "/mobile/api/login", map[string]any{
		"username": username, "password": password, "rememberMe": true, "captchaToken": "",
	})
	if err != nil {
		return false, err
	}
	switch r.ResponseStatus.Type {
	case "SUCCESSFUL":
		return false, l.c.ExchangeTicket(ctx, r.ServiceTicketID)
	case "MFA_REQUIRED":
		l.MFAMethod = r.CustomerMFAInfo.LastMethod
		if l.MFAMethod == "" {
			l.MFAMethod = "email"
		}
		return true, nil
	case "INVALID_USERNAME_PASSWORD":
		return false, ErrBadCredentials
	}
	return false, i18n.Errorf("connexion Garmin refusée (%s)", orUnknown(r.ResponseStatus.Type))
}

// Verify completes the sign-in with the two-step verification code.
func (l *Login) Verify(ctx context.Context, code string) error {
	r, err := l.post(ctx, "/mobile/api/mfa/verifyCode", map[string]any{
		"mfaMethod":           l.MFAMethod,
		"mfaVerificationCode": strings.TrimSpace(code),
		"rememberMyBrowser":   true,
		"reconsentList":       []string{},
		"mfaSetup":            false,
	})
	if err != nil {
		return err
	}
	if r.ResponseStatus.Type != "SUCCESSFUL" {
		return fmt.Errorf("%w (%s)", ErrBadCode, orUnknown(r.ResponseStatus.Type))
	}
	return l.c.ExchangeTicket(ctx, r.ServiceTicketID)
}

func orUnknown(s string) string {
	if s == "" {
		return i18n.T("réponse inconnue")
	}
	return s
}

type tokenResponse struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
}

func (c *Client) token(ctx context.Context, clientID, accept string, form url.Values) (int, *tokenResponse, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.DIAuth, strings.NewReader(form.Encode()))
	if err != nil {
		return 0, nil, err
	}
	appHeaders(req.Header)
	req.Header.Set("Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte(clientID+":")))
	req.Header.Set("Accept", accept)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Cache-Control", "no-cache")
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return 0, nil, i18n.Errorf("Garmin injoignable : %w", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	var t tokenResponse
	if resp.StatusCode/100 != 2 || json.Unmarshal(raw, &t) != nil || t.AccessToken == "" {
		return resp.StatusCode, nil, nil
	}
	return resp.StatusCode, &t, nil
}

// ExchangeTicket turns a sign-in service ticket into API tokens.
func (c *Client) ExchangeTicket(ctx context.Context, ticket string) error {
	ticket = strings.TrimSpace(ticket)
	if ticket == "" {
		return i18n.Error("Garmin n'a pas fourni de ticket de connexion")
	}
	last := 0
	for _, id := range diClientIDs {
		status, t, err := c.token(ctx, id, "application/json,text/html;q=0.9,*/*;q=0.8", url.Values{
			"client_id":      {id},
			"service_ticket": {ticket},
			"grant_type":     {grantTicket},
			"service_url":    {serviceURL},
		})
		if err != nil {
			return err
		}
		if status == http.StatusTooManyRequests {
			return i18n.Errorf("%w (HTTP 429 à l'échange du ticket)", ErrBlocked)
		}
		if t == nil {
			last = status
			continue
		}
		if claimed := jwt.String(t.AccessToken, "client_id"); claimed != "" {
			id = claimed
		}
		return c.store(Tokens{Access: t.AccessToken, Refresh: t.RefreshToken, ClientID: id})
	}
	return i18n.Errorf("Garmin a refusé le ticket de connexion (HTTP %d)", last)
}

// Refresh renews the access token with the refresh token.
func (c *Client) Refresh(ctx context.Context) error {
	if c.Tokens.Refresh == "" || c.Tokens.ClientID == "" {
		return ErrAuth
	}
	_, t, err := c.token(ctx, c.Tokens.ClientID, "application/json", url.Values{
		"grant_type":    {"refresh_token"},
		"client_id":     {c.Tokens.ClientID},
		"refresh_token": {c.Tokens.Refresh},
	})
	if err != nil {
		return err
	}
	if t == nil {
		return ErrAuth
	}
	next := Tokens{Access: t.AccessToken, Refresh: t.RefreshToken, ClientID: c.Tokens.ClientID}
	if next.Refresh == "" {
		next.Refresh = c.Tokens.Refresh
	}
	if claimed := jwt.String(t.AccessToken, "client_id"); claimed != "" {
		next.ClientID = claimed
	}
	return c.store(next)
}

// api sends an authenticated request, refreshing the session once if needed.
// The body is a byte slice so a 401 can be retried with the same content.
func (c *Client) api(ctx context.Context, method, path string, query url.Values, contentType string, body []byte, extra http.Header) (int, []byte, error) {
	if c.Tokens.Access == "" {
		return 0, nil, ErrAuth
	}
	if jwt.ExpiresWithin(c.Tokens.Access, 15*time.Minute) {
		if err := c.Refresh(ctx); err != nil && jwt.ExpiresWithin(c.Tokens.Access, 0) {
			return 0, nil, err
		}
	}
	target := c.API + path
	if len(query) > 0 {
		target += "?" + query.Encode()
	}
	for attempt := 0; ; attempt++ {
		var reader io.Reader
		if body != nil {
			reader = bytes.NewReader(body)
		}
		req, err := http.NewRequestWithContext(ctx, method, target, reader)
		if err != nil {
			return 0, nil, err
		}
		appHeaders(req.Header)
		req.Header.Set("Authorization", "Bearer "+c.Tokens.Access)
		req.Header.Set("Accept", "application/json")
		if contentType != "" {
			req.Header.Set("Content-Type", contentType)
		}
		for k, v := range extra {
			req.Header[k] = v
		}
		resp, err := c.HTTP.Do(req)
		if err != nil {
			return 0, nil, i18n.Errorf("Garmin injoignable : %w", err)
		}
		raw, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
		resp.Body.Close()
		if err != nil {
			return 0, nil, i18n.Errorf("réponse Garmin interrompue : %w", err)
		}
		if resp.StatusCode != http.StatusUnauthorized {
			return resp.StatusCode, raw, nil
		}
		if attempt > 0 {
			return resp.StatusCode, raw, ErrAuth
		}
		if err := c.Refresh(ctx); err != nil {
			return resp.StatusCode, raw, err
		}
	}
}

// flexInt accepts a JSON number, a numeric string or null.
type flexInt int64

func (f *flexInt) UnmarshalJSON(b []byte) error {
	n, _ := strconv.ParseInt(strings.Trim(string(b), `"`), 10, 64)
	*f = flexInt(n)
	return nil
}

// DisplayName returns the account's name, which proves the session works.
func (c *Client) DisplayName(ctx context.Context) (string, error) {
	status, raw, err := c.api(ctx, http.MethodGet, "/userprofile-service/socialProfile", nil, "", nil, nil)
	if err != nil {
		return "", err
	}
	if status/100 != 2 {
		return "", i18n.Errorf("Garmin a répondu HTTP %d", status)
	}
	var p struct {
		FullName    string `json:"fullName"`
		DisplayName string `json:"displayName"`
	}
	_ = json.Unmarshal(raw, &p)
	if p.FullName != "" {
		return p.FullName, nil
	}
	return p.DisplayName, nil
}

// Device is a Garmin device registered on the account, reduced to what a
// device profile needs. The serial number is not decoded.
type Device struct {
	Name     string
	Product  uint16 // FIT product number: the digits of part number 006-B4315-00
	Software uint16 // hundredths: 2952 = 29.52, 0 when unknown
	Primary  bool   // the account's primary training device
}

// Devices lists the account's devices a profile can be built from, the primary
// training device first. Devices Garmin computes no training effect for
// (scales, sensors) are left out.
func (c *Client) Devices(ctx context.Context) ([]Device, error) {
	status, raw, err := c.api(ctx, http.MethodGet, "/device-service/deviceregistration/devices", nil, "", nil, nil)
	if err != nil {
		return nil, err
	}
	if status/100 != 2 {
		return nil, i18n.Errorf("liste des appareils Garmin : HTTP %d", status)
	}
	var rows []struct {
		ID      flexInt `json:"deviceId"`
		Name    string  `json:"productDisplayName"`
		Display string  `json:"displayName"`
		Part    string  `json:"partNumber"`
		Major   flexInt `json:"currentFirmwareVersionMajor"`
		Minor   flexInt `json:"currentFirmwareVersionMinor"`
		Effect  *bool   `json:"aerobicTrainingEffectCapable"`
	}
	if err := json.Unmarshal(raw, &rows); err != nil {
		return nil, i18n.Error("liste des appareils Garmin illisible")
	}
	primary := c.primaryDevice(ctx)
	var all []Device
	for _, r := range rows {
		digits, ok := strings.CutPrefix(r.Part, "006-B")
		digits, _, _ = strings.Cut(digits, "-")
		product, err := strconv.ParseUint(digits, 10, 16)
		if !ok || err != nil || product == 0 || (r.Effect != nil && !*r.Effect) {
			continue
		}
		d := Device{Name: r.Name, Product: uint16(product), Primary: primary != 0 && int64(r.ID) == primary}
		if d.Name == "" {
			d.Name = r.Display
		}
		if r.Major > 0 && r.Major < 655 && r.Minor >= 0 && r.Minor < 100 {
			d.Software = uint16(r.Major*100 + r.Minor)
		}
		if d.Primary {
			all = append([]Device{d}, all...)
		} else {
			all = append(all, d)
		}
	}
	var out []Device
	seen := map[[2]uint16]bool{}
	for _, d := range all {
		// two units of the same model give the same profile
		if key := [2]uint16{d.Product, d.Software}; !seen[key] {
			seen[key] = true
			out = append(out, d)
		}
	}
	return out, nil
}

// primaryDevice returns the id of the primary training device, 0 when unknown.
func (c *Client) primaryDevice(ctx context.Context) int64 {
	status, raw, err := c.api(ctx, http.MethodGet, "/web-gateway/device-info/primary-training-device", nil, "", nil, nil)
	if err != nil || status/100 != 2 {
		return 0
	}
	var p struct {
		Device struct {
			ID flexInt `json:"deviceId"`
		} `json:"PrimaryTrainingDevice"`
	}
	_ = json.Unmarshal(raw, &p)
	return int64(p.Device.ID)
}

// Activity is one entry of the Garmin Connect activity list.
type Activity struct {
	ID       int64
	Name     string
	Type     string
	Start    time.Time // UTC
	Duration time.Duration
}

// Activities lists the activities between two days (inclusive).
func (c *Client) Activities(ctx context.Context, from, to time.Time) ([]Activity, error) {
	const limit = 100
	var out []Activity
	for start := 0; start < 2000; start += limit {
		status, raw, err := c.api(ctx, http.MethodGet, "/activitylist-service/activities/search/activities", url.Values{
			"startDate": {from.Format(time.DateOnly)},
			"endDate":   {to.Format(time.DateOnly)},
			"start":     {strconv.Itoa(start)},
			"limit":     {strconv.Itoa(limit)},
		}, "", nil, nil)
		if err != nil {
			return nil, err
		}
		if status/100 != 2 {
			return nil, i18n.Errorf("liste des activités Garmin : HTTP %d", status)
		}
		var rows []struct {
			ID       flexInt `json:"activityId"`
			Name     string  `json:"activityName"`
			StartGMT string  `json:"startTimeGMT"`
			Duration float64 `json:"duration"`
			Type     struct {
				Key string `json:"typeKey"`
			} `json:"activityType"`
		}
		if err := json.Unmarshal(raw, &rows); err != nil {
			return nil, i18n.Error("liste des activités Garmin illisible")
		}
		for _, r := range rows {
			started, err := time.Parse(time.DateTime, r.StartGMT)
			if err != nil {
				return nil, i18n.Errorf("activité Garmin %d sans heure de début lisible", r.ID)
			}
			out = append(out, Activity{
				ID: int64(r.ID), Name: r.Name, Type: r.Type.Key, Start: started.UTC(),
				Duration: time.Duration(r.Duration * float64(time.Second)),
			})
		}
		if len(rows) < limit {
			break
		}
	}
	return out, nil
}

// Rename sets the name of an activity. It is the only change this package
// makes to an existing activity.
func (c *Client) Rename(ctx context.Context, id int64, name string) error {
	ref := strconv.FormatInt(id, 10)
	body, err := json.Marshal(map[string]string{"activityId": ref, "activityName": name})
	if err != nil {
		return err
	}
	status, _, err := c.api(ctx, http.MethodPut, "/activity-service/activity/"+ref, nil, "application/json", body, nil)
	if err != nil {
		return err
	}
	if status/100 != 2 {
		return i18n.Errorf("Garmin a répondu HTTP %d au renommage", status)
	}
	return nil
}

// Mode selects how a file is handed to Garmin Connect.
type Mode string

const (
	// ModeClassic is the regular upload endpoint.
	ModeClassic Mode = "classic"
	// ModeImport marks the file as an import, which Garmin does not pass on to linked apps.
	ModeImport Mode = "import"
)

func ParseMode(s string) (Mode, bool) {
	switch m := Mode(strings.ToLower(strings.TrimSpace(s))); m {
	case ModeClassic, ModeImport:
		return m, true
	}
	return "", false
}

// Upload outcomes.
const (
	Created   = "created"   // Garmin returned the new activity
	Duplicate = "duplicate" // Garmin already had this activity
	Rejected  = "rejected"  // Garmin refused the file: nothing was created
	Pending   = "pending"   // accepted, still being processed
)

type UploadResult struct {
	Status     string
	ActivityID int64
	Message    string
}

type importResult struct {
	Successes []struct {
		InternalID flexInt `json:"internalId"`
		ActivityID flexInt `json:"activityId"`
	} `json:"successes"`
	Failures []struct {
		InternalID flexInt `json:"internalId"`
		Messages   []struct {
			Code    flexInt `json:"code"`
			Content string  `json:"content"`
		} `json:"messages"`
	} `json:"failures"`
}

// Upload sends one activity file, once. A returned error means the outcome
// is unknown; the caller must not send the file again without checking.
func (c *Client) Upload(ctx context.Context, filename string, data []byte, mode Mode) (UploadResult, error) {
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	part, err := form.CreateFormFile("file", filename) // sent as application/octet-stream
	if err != nil {
		return UploadResult{}, err
	}
	part.Write(data)
	form.Close()

	path, extra := "/upload-service/upload", http.Header(nil)
	if mode == ModeImport {
		path = "/upload-service/upload/fit"
		extra = http.Header{"Nk": {"NT"}, "Origin": {"https://sso.garmin.com"}, "User-Agent": {"GCM-iOS-5.7.2.1"}}
	}
	status, raw, err := c.api(ctx, http.MethodPost, path, nil, form.FormDataContentType(), body.Bytes(), extra)
	if err != nil && (errors.Is(err, ErrAuth) || status == http.StatusUnauthorized) {
		return UploadResult{Status: Rejected, Message: err.Error()}, nil // refused before anything was created
	}
	if err != nil {
		return UploadResult{}, err
	}

	var wrapper struct {
		Result  *importResult `json:"detailedImportResult"`
		Message string        `json:"message"`
	}
	_ = json.Unmarshal(raw, &wrapper)
	if r := wrapper.Result; r != nil {
		for _, s := range r.Successes {
			if id := max(int64(s.ActivityID), int64(s.InternalID)); id > 0 {
				return UploadResult{Status: Created, ActivityID: id}, nil
			}
		}
		for _, f := range r.Failures {
			var text []string
			for _, m := range f.Messages {
				if m.Code == 202 {
					return UploadResult{Status: Duplicate, ActivityID: int64(f.InternalID), Message: m.Content}, nil
				}
				text = append(text, m.Content)
			}
			return UploadResult{Status: Rejected, Message: strings.Join(text, i18n.T(" ; "))}, nil
		}
	}
	switch {
	case status == http.StatusConflict:
		return UploadResult{Status: Duplicate, Message: "HTTP 409"}, nil
	case status/100 == 2:
		return UploadResult{Status: Pending}, nil
	case status/100 == 4:
		msg := i18n.F("HTTP %d", status)
		if wrapper.Message != "" {
			msg = i18n.F("HTTP %d : %s", status, wrapper.Message)
		}
		return UploadResult{Status: Rejected, Message: msg}, nil
	}
	return UploadResult{}, i18n.Errorf("Garmin a répondu HTTP %d à l'envoi", status)
}

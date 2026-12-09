// Package mywhoosh talks to the (unofficial) MyWhoosh account API: login,
// ride list and download of the original activity file.
package mywhoosh

import (
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"mw2garmin/internal/i18n"
	"mw2garmin/internal/jwt"
	"mw2garmin/internal/uuid"
)

const (
	defaultLoginURL   = "https://services.mywhoosh.com/http-service/api/login"
	defaultRefreshURL = "https://services.mywhoosh.com/http-service/api/tokens/generate"
	defaultProfileURL = "https://service14.mywhoosh.com/v2/rider/profile/"

	maxFileBytes = 64 << 20
	maxPages     = 40
)

var (
	// ErrDeviceTrust means MyWhoosh e-mailed a link to approve this device ID.
	ErrDeviceTrust = i18n.Error("MyWhoosh demande de valider cet appareil")
	// ErrAuth means there is no usable session.
	ErrAuth = i18n.Error("session MyWhoosh absente ou expirée : lance « mw2garmin login mywhoosh »")
)

// Tokens is the cached session. It never contains the password.
type Tokens struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token,omitempty"`
	WhooshID     string `json:"whoosh_id,omitempty"`
}

type Client struct {
	HTTP       *http.Client
	LoginURL   string
	RefreshURL string
	ProfileURL string
	DeviceID   string // must stay the same across logins: device trust is tied to it
	Tokens     Tokens
	Save       func(Tokens) error // called whenever the tokens change
}

func New(deviceID string, httpClient *http.Client) *Client {
	return &Client{
		HTTP:       httpClient,
		LoginURL:   defaultLoginURL,
		RefreshURL: defaultRefreshURL,
		ProfileURL: defaultProfileURL,
		DeviceID:   deviceID,
	}
}

// flex accepts a JSON string or number.
type flex string

func (f *flex) UnmarshalJSON(b []byte) error {
	*f = flex(strings.Trim(string(b), `"`))
	if *f == "null" {
		*f = ""
	}
	return nil
}

type tokenResponse struct {
	Success      *bool  `json:"Success"`
	Message      string `json:"Message"`
	AccessToken  string `json:"AccessToken"`
	RefreshToken string `json:"RefreshToken"`
	WhooshID     flex   `json:"WhooshId"`
	LoginType    flex   `json:"LoginType"`
}

func (c *Client) send(ctx context.Context, method, target, bearer string, payload any) (int, []byte, error) {
	var body io.Reader
	if payload != nil {
		data, err := json.Marshal(payload)
		if err != nil {
			return 0, nil, err
		}
		body = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, target, body)
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Accept", "application/json")
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return 0, nil, i18n.Errorf("MyWhoosh injoignable : %w", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return 0, nil, i18n.Errorf("réponse MyWhoosh interrompue : %w", err)
	}
	return resp.StatusCode, raw, nil
}

func (c *Client) store(t Tokens) error {
	c.Tokens = t
	if c.Save == nil {
		return nil
	}
	return c.Save(t)
}

// Login opens a session. The password is sent to MyWhoosh and kept nowhere.
func (c *Client) Login(ctx context.Context, username, password string) error {
	status, raw, err := c.send(ctx, http.MethodPost, c.LoginURL, "", map[string]any{
		"Username":      username,
		"Password":      password,
		"Platform":      "Android",
		"Action":        1001,
		"CorrelationId": uuid.New(),
		"DeviceId":      c.DeviceID,
		"Authorization": "",
	})
	if err != nil {
		return err
	}
	var r tokenResponse
	if json.Unmarshal(raw, &r) != nil {
		return i18n.Errorf("réponse inattendue de MyWhoosh à la connexion (HTTP %d)", status)
	}
	if strings.Contains(strings.ToLower(r.Message), "device trust") || (r.LoginType == "6" && r.AccessToken == "") {
		return ErrDeviceTrust
	}
	if r.AccessToken == "" || (r.Success != nil && !*r.Success) {
		if r.Message != "" {
			return i18n.Errorf("connexion MyWhoosh refusée : %s", r.Message)
		}
		return i18n.Errorf("connexion MyWhoosh refusée (HTTP %d)", status)
	}
	return c.store(Tokens{AccessToken: r.AccessToken, RefreshToken: r.RefreshToken, WhooshID: string(r.WhooshID)})
}

// Refresh trades the refresh token for a new access token.
func (c *Client) Refresh(ctx context.Context) error {
	if c.Tokens.RefreshToken == "" {
		return ErrAuth
	}
	status, raw, err := c.send(ctx, http.MethodGet, c.RefreshURL, c.Tokens.RefreshToken, nil)
	if err != nil {
		return err
	}
	var r tokenResponse
	if status/100 != 2 || json.Unmarshal(raw, &r) != nil || r.AccessToken == "" {
		return ErrAuth
	}
	t := c.Tokens
	t.AccessToken = r.AccessToken
	if r.RefreshToken != "" {
		t.RefreshToken = r.RefreshToken
	}
	return c.store(t)
}

// call posts to the rider profile API, refreshing the session once if needed.
func (c *Client) call(ctx context.Context, path string, payload any) ([]byte, error) {
	if c.Tokens.AccessToken == "" {
		return nil, ErrAuth
	}
	if jwt.ExpiresWithin(c.Tokens.AccessToken, time.Hour) {
		if err := c.Refresh(ctx); err != nil && jwt.ExpiresWithin(c.Tokens.AccessToken, 0) {
			return nil, err
		}
	}
	for attempt := 0; ; attempt++ {
		status, raw, err := c.send(ctx, http.MethodPost, c.ProfileURL+path, c.Tokens.AccessToken, payload)
		if err != nil {
			return nil, err
		}
		switch {
		case status/100 == 2:
			return raw, nil
		case (status == http.StatusUnauthorized || status == http.StatusForbidden) && attempt == 0:
			if err := c.Refresh(ctx); err != nil {
				return nil, err
			}
		case status == http.StatusUnauthorized || status == http.StatusForbidden:
			return nil, ErrAuth
		default:
			return nil, i18n.Errorf("MyWhoosh a répondu HTTP %d sur %s", status, path)
		}
	}
}

// Ride is one activity of the MyWhoosh history.
type Ride struct {
	ID         string
	Title      string
	Start      time.Time // UTC, zero when unknown
	Duration   time.Duration
	DistanceKm float64
	FileRef    any // activityFileId exactly as MyWhoosh sent it, nil when there is no file
}

// Name is the title to display, with a placeholder for untitled rides.
func (r Ride) Name() string {
	if r.Title == "" {
		return i18n.T("Séance sans titre")
	}
	return r.Title
}

func text(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case json.Number:
		return x.String()
	}
	return ""
}

func number(v any) float64 {
	f, _ := strconv.ParseFloat(text(v), 64)
	return f
}

// clock parses "HH:MM:SS.mmm".
func clock(s string) time.Duration {
	parts := strings.Split(s, ":")
	if len(parts) != 3 {
		return 0
	}
	h, err1 := strconv.Atoi(parts[0])
	m, err2 := strconv.Atoi(parts[1])
	sec, err3 := strconv.ParseFloat(parts[2], 64)
	if err1 != nil || err2 != nil || err3 != nil {
		return 0
	}
	return time.Duration(h)*time.Hour + time.Duration(m)*time.Minute + time.Duration(sec*float64(time.Second))
}

func parseRide(row map[string]any) (Ride, bool) {
	r := Ride{ID: text(row["id"]), Title: text(row["title"])}
	if r.ID == "" {
		return r, false
	}
	if t, err := time.Parse(time.RFC3339Nano, text(row["startDatetime"])); err == nil {
		r.Start = t.UTC()
	} else if unix := number(row["date"]); unix > 0 {
		r.Start = time.Unix(int64(unix), 0).UTC()
	}
	r.Duration = clock(text(row["rideDuration"]))
	r.DistanceKm = number(row["distance"])
	if ref := text(row["activityFileId"]); ref != "" && ref != "0" {
		r.FileRef = row["activityFileId"]
	}
	return r, true
}

func (c *Client) page(ctx context.Context, n int) ([]Ride, int, error) {
	raw, err := c.call(ctx, "activities", map[string]any{"sortDate": "DESC", "page": n})
	if err != nil {
		return nil, 0, err
	}
	var resp struct {
		Data struct {
			Results    []map[string]any `json:"results"`
			TotalPages json.Number      `json:"totalPages"`
		} `json:"data"`
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&resp); err != nil {
		return nil, 0, i18n.Error("liste des séances MyWhoosh illisible")
	}
	var rides []Ride
	for _, row := range resp.Data.Results {
		if r, ok := parseRide(row); ok {
			rides = append(rides, r)
		}
	}
	total, _ := strconv.Atoi(resp.Data.TotalPages.String())
	return rides, total, nil
}

// Rides lists the rides started at or after since, newest first.
func (c *Client) Rides(ctx context.Context, since time.Time) ([]Ride, error) {
	var out []Ride
	seen := map[string]bool{}
	for n := 1; n <= maxPages; n++ {
		rides, total, err := c.page(ctx, n)
		if err != nil {
			return nil, err
		}
		older := false
		for _, r := range rides {
			if !r.Start.IsZero() && r.Start.Before(since) {
				older = true
				continue
			}
			if !seen[r.ID] {
				seen[r.ID] = true
				out = append(out, r)
			}
		}
		if older || len(rides) == 0 || n >= total {
			break
		}
	}
	return out, nil
}

// Download fetches the ride's original FIT file.
func (c *Client) Download(ctx context.Context, r Ride) ([]byte, error) {
	if r.FileRef == nil {
		return nil, i18n.Error("cette séance n'a pas de fichier téléchargeable")
	}
	raw, err := c.call(ctx, "download-activity-file", map[string]any{"fileId": r.FileRef})
	if err != nil {
		return nil, err
	}
	var resp struct {
		Data any `json:"data"`
	}
	_ = json.Unmarshal(raw, &resp)
	link, _ := resp.Data.(string)
	target, err := url.Parse(link)
	if err != nil || target.Scheme != "https" || target.Host == "" {
		return nil, i18n.Error("MyWhoosh n'a pas fourni de lien de téléchargement")
	}
	// The link is pre-signed: it must not receive the account token.
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target.String(), nil)
	if err != nil {
		return nil, err
	}
	res, err := c.HTTP.Do(req)
	if err != nil {
		return nil, i18n.Errorf("téléchargement interrompu : %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode/100 != 2 {
		return nil, i18n.Errorf("téléchargement refusé (HTTP %d)", res.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, maxFileBytes+1))
	if err != nil {
		return nil, i18n.Errorf("téléchargement interrompu : %w", err)
	}
	return Unwrap(data)
}

func isFIT(b []byte) bool { return len(b) >= 14 && string(b[8:12]) == ".FIT" }

// Unwrap returns the FIT file held in a download, which may be gzip or ZIP.
func Unwrap(data []byte) ([]byte, error) {
	if len(data) > maxFileBytes {
		return nil, i18n.Error("fichier d'activité trop volumineux")
	}
	limited := func(r io.Reader) ([]byte, error) {
		out, err := io.ReadAll(io.LimitReader(r, maxFileBytes+1))
		if err == nil && len(out) > maxFileBytes {
			err = i18n.Error("fichier d'activité trop volumineux")
		}
		return out, err
	}
	switch {
	case isFIT(data):
		return data, nil
	case bytes.HasPrefix(data, []byte{0x1f, 0x8b}):
		zr, err := gzip.NewReader(bytes.NewReader(data))
		if err != nil {
			return nil, i18n.Errorf("archive gzip illisible : %w", err)
		}
		if data, err = limited(zr); err != nil {
			return nil, i18n.Errorf("archive gzip illisible : %w", err)
		}
	case bytes.HasPrefix(data, []byte("PK\x03\x04")):
		zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
		if err != nil {
			return nil, i18n.Errorf("archive ZIP illisible : %w", err)
		}
		var members []*zip.File
		for _, f := range zr.File {
			if strings.HasSuffix(strings.ToLower(f.Name), ".fit") {
				members = append(members, f)
			}
		}
		if len(members) != 1 {
			return nil, i18n.Errorf("l'archive ZIP contient %d fichier(s) FIT au lieu d'un seul", len(members))
		}
		rc, err := members[0].Open()
		if err != nil {
			return nil, i18n.Errorf("archive ZIP illisible : %w", err)
		}
		defer rc.Close()
		if data, err = limited(rc); err != nil {
			return nil, i18n.Errorf("archive ZIP illisible : %w", err)
		}
	}
	if !isFIT(data) {
		kind := i18n.T("données non reconnues")
		switch trimmed := bytes.TrimSpace(data); {
		case len(trimmed) == 0:
			kind = i18n.T("réponse vide")
		case bytes.Contains(trimmed[:min(len(trimmed), 512)], []byte("<gpx")):
			kind = i18n.T("fichier GPX (non pris en charge : pas de données d'entraînement)")
		case trimmed[0] == '<':
			kind = i18n.T("HTML ou XML")
		case trimmed[0] == '{' || trimmed[0] == '[':
			kind = "JSON"
		}
		return nil, i18n.Errorf("le téléchargement n'est pas un fichier FIT (%s, %d octets)", kind, len(data))
	}
	return data, nil
}

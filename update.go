package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"mw2garmin/internal/i18n"
)

const (
	repoURL     = "https://github.com/cavanierc/mw2garmin"
	releasesURL = repoURL + "/releases/latest"
	releasesAPI = "https://api.github.com/repos/cavanierc/mw2garmin/releases/latest"
)

// latestVersion asks GitHub which version is the latest published one ("1.2.3").
// The request carries nothing about the user: no account, no identifier.
func latestVersion(ctx context.Context, client *http.Client, endpoint string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "mw2garmin/"+version)
	resp, err := client.Do(req)
	if err != nil {
		return "", i18n.Errorf("GitHub injoignable : %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", i18n.Errorf("GitHub a répondu HTTP %d", resp.StatusCode)
	}
	var release struct {
		Tag string `json:"tag_name"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&release); err != nil {
		return "", i18n.Error("réponse de GitHub illisible")
	}
	latest := strings.TrimPrefix(release.Tag, "v")
	if _, ok := parseVersion(latest); !ok {
		return "", i18n.Errorf("version publiée illisible : « %s »", release.Tag)
	}
	return latest, nil
}

func parseVersion(s string) (v [3]int, ok bool) {
	parts := strings.Split(s, ".")
	if len(parts) != 3 {
		return v, false
	}
	for i, p := range parts {
		// digits only: Atoi alone would take a sign, and the version goes into a URL
		if p == "" || len(p) > 6 || strings.Trim(p, "0123456789") != "" || (len(p) > 1 && p[0] == '0') {
			return v, false
		}
		v[i], _ = strconv.Atoi(p)
	}
	return v, true
}

// newer reports whether version a is later than version b.
func newer(a, b string) bool {
	va, okA := parseVersion(a)
	vb, okB := parseVersion(b)
	if !okA || !okB {
		return false
	}
	for i := range va {
		if va[i] != vb[i] {
			return va[i] > vb[i]
		}
	}
	return false
}

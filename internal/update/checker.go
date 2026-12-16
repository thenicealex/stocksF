package update

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"strings"
	"time"
)

const (
	DefaultRepo    = "thenicealex/stocksF"
	DefaultAPIBase = "https://api.github.com"

	checkTimeout    = 10 * time.Second
	maxAPIRespBytes = 1 << 20 // 1 MiB
)

// Release describes a GitHub Release that can be downloaded and installed.
type Release struct {
	Version      string
	TagName      string
	HTMLURL      string
	Notes        string
	DMGName      string
	DMGURL       string
	DMGSize      int64
	ChecksumsURL string
}

// CheckResult is the outcome of querying the latest release against the running version.
type CheckResult struct {
	CurrentVersion string
	Latest         *Release
	Available      bool
}

// Checker queries GitHub Releases using a caller-supplied (proxy-aware) HTTP client.
type Checker struct {
	Client        *http.Client
	Repo          string
	APIBase       string
	AllowInsecure bool // tests only (httptest.Server uses http://)
}

type ghRelease struct {
	TagName    string    `json:"tag_name"`
	HTMLURL    string    `json:"html_url"`
	Body       string    `json:"body"`
	Draft      bool      `json:"draft"`
	Prerelease bool      `json:"prerelease"`
	Assets     []ghAsset `json:"assets"`
}

type ghAsset struct {
	Name               string `json:"name"`
	BrowserDownloadURL string `json:"browser_download_url"`
	Size               int64  `json:"size"`
}

// Check fetches the latest GitHub release and compares it against currentVersion.
func (c *Checker) Check(ctx context.Context, currentVersion string) (CheckResult, error) {
	res := CheckResult{CurrentVersion: strings.TrimPrefix(strings.TrimSpace(currentVersion), "v")}
	repo := strings.TrimSpace(c.Repo)
	if repo == "" {
		repo = DefaultRepo
	}
	base := strings.TrimRight(strings.TrimSpace(c.APIBase), "/")
	if base == "" {
		base = DefaultAPIBase
	}

	reqCtx, cancel := context.WithTimeout(ctx, checkTimeout)
	defer cancel()

	endpoint := fmt.Sprintf("%s/repos/%s/releases/latest", base, repo)
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, endpoint, nil)
	if err != nil {
		return res, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	uaVer := res.CurrentVersion
	if uaVer == "" {
		uaVer = "dev"
	}
	req.Header.Set("User-Agent", "stocksF/"+uaVer)

	client := c.Client
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(req)
	if err != nil {
		return res, err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotFound {
		return res, nil
	}
	if resp.StatusCode != http.StatusOK {
		return res, fmt.Errorf("github releases returned HTTP %d", resp.StatusCode)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxAPIRespBytes))
	if err != nil {
		return res, err
	}

	var gh ghRelease
	if err := json.Unmarshal(body, &gh); err != nil {
		return res, fmt.Errorf("decode release metadata: %w", err)
	}
	if gh.TagName == "" {
		return res, errors.New("release metadata missing tag_name")
	}

	rel := &Release{
		Version: strings.TrimPrefix(strings.TrimSpace(gh.TagName), "v"),
		TagName: strings.TrimSpace(gh.TagName),
		HTMLURL: strings.TrimSpace(gh.HTMLURL),
		Notes:   strings.TrimSpace(gh.Body),
	}
	for _, a := range gh.Assets {
		name := path.Base(strings.TrimSpace(a.Name))
		lower := strings.ToLower(name)
		dl := strings.TrimSpace(a.BrowserDownloadURL)
		if !c.validDownloadURL(dl) {
			continue
		}
		switch {
		case strings.HasSuffix(lower, ".dmg") && rel.DMGURL == "":
			rel.DMGName = name
			rel.DMGURL = dl
			rel.DMGSize = a.Size
		case (lower == "sha256sums.txt" || strings.HasSuffix(lower, "sha256sums.txt")) && rel.ChecksumsURL == "":
			rel.ChecksumsURL = dl
		}
	}

	res.Latest = rel
	res.Available = IsNewer(rel.Version, res.CurrentVersion)
	return res, nil
}

func (c *Checker) validDownloadURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return false
	}
	if u.Scheme == "https" {
		return true
	}
	return c.AllowInsecure && u.Scheme == "http"
}

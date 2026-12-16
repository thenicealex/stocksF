package update

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSemVerParseAndCompare(t *testing.T) {
	if !IsNewer("v0.5.1", "0.5.0") {
		t.Fatal("expected v0.5.1 > 0.5.0")
	}
	if !IsNewer("0.6.0", "0.5.9") {
		t.Fatal("expected 0.6.0 > 0.5.9")
	}
	if !IsNewer("1.0.0", "0.9.9") {
		t.Fatal("expected 1.0.0 > 0.9.9")
	}
	if !IsNewer("0.5.0", "0.5.0-rc.1") {
		t.Fatal("expected stable 0.5.0 > prerelease 0.5.0-rc.1")
	}
	if IsNewer("0.5.0", "0.5.0") {
		t.Fatal("equal versions must not be newer")
	}
	if IsNewer("0.4.9", "0.5.0") {
		t.Fatal("older version must not be newer")
	}
	if IsNewer("not-a-ver", "0.5.0") {
		t.Fatal("invalid candidate must not be newer")
	}
}

func TestCheckerFindsNewerRelease(t *testing.T) {
	var srvURL string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/repos/thenicealex/stocksF/releases/latest" {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"tag_name": "v0.6.0",
			"html_url": "https://github.com/thenicealex/stocksF/releases/tag/v0.6.0",
			"body":     "Bug fixes and improvements",
			"assets": []map[string]any{
				{
					"name":                 "stocksf-0.6.0-universal.dmg",
					"browser_download_url": srvURL + "/dl/stocksf-0.6.0-universal.dmg",
					"size":                 12345,
				},
				{
					"name":                 "SHA256SUMS.txt",
					"browser_download_url": srvURL + "/dl/SHA256SUMS.txt",
					"size":                 100,
				},
			},
		})
	}))
	defer srv.Close()
	srvURL = srv.URL

	chk := &Checker{
		Client:        srv.Client(),
		APIBase:       srv.URL,
		AllowInsecure: true,
	}
	res, err := chk.Check(context.Background(), "0.5.0")
	if err != nil {
		t.Fatalf("Check failed: %v", err)
	}
	if !res.Available || res.Latest == nil {
		t.Fatalf("expected update available, got %+v", res)
	}
	if res.Latest.Version != "0.6.0" || res.Latest.DMGName != "stocksf-0.6.0-universal.dmg" {
		t.Fatalf("unexpected release: %+v", res.Latest)
	}
	if res.Latest.ChecksumsURL == "" {
		t.Fatal("expected ChecksumsURL to be populated")
	}

	// Same version reports not available.
	resSame, err := chk.Check(context.Background(), "0.6.0")
	if err != nil {
		t.Fatalf("Check same version failed: %v", err)
	}
	if resSame.Available {
		t.Fatal("expected Available=false when already on latest")
	}
}

func TestChecker404IsNoReleaseNotError(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	defer srv.Close()

	chk := &Checker{Client: srv.Client(), APIBase: srv.URL}
	res, err := chk.Check(context.Background(), "0.5.0")
	if err != nil {
		t.Fatalf("404 should not error, got %v", err)
	}
	if res.Available || res.Latest != nil {
		t.Fatalf("expected empty result on 404, got %+v", res)
	}
}

func TestDownloadAndVerifySuccessAndCacheReuse(t *testing.T) {
	payload := []byte("fake-universal-dmg-binary-contents-for-testing-1234567890")
	sum := sha256.Sum256(payload)
	sumHex := hex.EncodeToString(sum[:])

	dmgHits := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/SHA256SUMS.txt":
			_, _ = w.Write([]byte(sumHex + "  stocksf-0.6.0-universal.dmg\n"))
		case "/stocksf-0.6.0-universal.dmg":
			dmgHits++
			_, _ = w.Write(payload)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	cacheDir := t.TempDir()
	rel := Release{
		Version:      "0.6.0",
		DMGName:      "stocksf-0.6.0-universal.dmg",
		DMGURL:       srv.URL + "/stocksf-0.6.0-universal.dmg",
		DMGSize:      int64(len(payload)),
		ChecksumsURL: srv.URL + "/SHA256SUMS.txt",
	}

	var phases []string
	dmgPath, err := DownloadAndVerify(context.Background(), rel, DownloadOptions{
		Client:        srv.Client(),
		CacheDir:      cacheDir,
		AllowInsecure: true,
		OnProgress: func(p Progress) {
			phases = append(phases, p.Phase)
		},
	})
	if err != nil {
		t.Fatalf("DownloadAndVerify failed: %v", err)
	}
	got, err := os.ReadFile(dmgPath)
	if err != nil || string(got) != string(payload) {
		t.Fatalf("downloaded payload mismatch: err=%v", err)
	}
	if dmgHits != 1 {
		t.Fatalf("expected 1 dmg download, got %d", dmgHits)
	}
	if len(phases) == 0 {
		t.Fatal("expected progress callbacks")
	}

	// Second call reuses the verified cached file without re-downloading DMG.
	dmgPath2, err := DownloadAndVerify(context.Background(), rel, DownloadOptions{
		Client:        srv.Client(),
		CacheDir:      cacheDir,
		AllowInsecure: true,
	})
	if err != nil || dmgPath2 != dmgPath {
		t.Fatalf("expected cache reuse: path=%q err=%v", dmgPath2, err)
	}
	if dmgHits != 1 {
		t.Fatalf("expected cached dmg reuse without extra GET, got %d hits", dmgHits)
	}
}

func TestDownloadAndVerifyRejectsTamperedDMG(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/SHA256SUMS.txt":
			_, _ = w.Write([]byte(strings.Repeat("a", 64) + "  stocksf-0.6.0.dmg\n"))
		case "/stocksf-0.6.0.dmg":
			_, _ = w.Write([]byte("tampered-bytes"))
		}
	}))
	defer srv.Close()

	cacheDir := t.TempDir()
	rel := Release{
		Version:      "0.6.0",
		DMGName:      "stocksf-0.6.0.dmg",
		DMGURL:       srv.URL + "/stocksf-0.6.0.dmg",
		ChecksumsURL: srv.URL + "/SHA256SUMS.txt",
	}
	_, err := DownloadAndVerify(context.Background(), rel, DownloadOptions{
		Client:        srv.Client(),
		CacheDir:      cacheDir,
		AllowInsecure: true,
	})
	if err == nil || !strings.Contains(err.Error(), "SHA-256 mismatch") {
		t.Fatalf("expected SHA-256 mismatch error, got %v", err)
	}
	entries, _ := os.ReadDir(cacheDir)
	if len(entries) != 0 {
		t.Fatalf("expected failed temp files cleaned up, found %d entries", len(entries))
	}
}

func TestAppBundleDetectionAndTranslocation(t *testing.T) {
	bundle, ok := AppBundleFromExecutable("/Applications/stocksF.app/Contents/MacOS/stocksF")
	if !ok || bundle != "/Applications/stocksF.app" {
		t.Fatalf("unexpected bundle: %q ok=%v", bundle, ok)
	}
	if _, ok := AppBundleFromExecutable("/usr/local/bin/stocksF"); ok {
		t.Fatal("non-bundle binary should return ok=false")
	}
	if CanReplaceInPlace("/private/var/folders/xx/AppTranslocation/ABC/d/stocksF.app") {
		t.Fatal("AppTranslocation path must not be replaceable in place")
	}
	if CanReplaceInPlace("/Volumes/stocksF/stocksF.app") {
		t.Fatal("/Volumes path must not be replaceable in place")
	}
}

func TestInstallFromDMGReplacesBundleAtomically(t *testing.T) {
	appsDir := t.TempDir()
	currentApp := filepath.Join(appsDir, "stocksF.app")
	execPath := filepath.Join(currentApp, "Contents", "MacOS", "stocksF")
	if err := os.MkdirAll(filepath.Dir(execPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(execPath, []byte("old-binary"), 0o755); err != nil {
		t.Fatal(err)
	}

	var detached, reopened bool
	var reopenPID int
	outcome, err := InstallFromDMG(context.Background(), "/tmp/fake.dmg", InstallOptions{
		ExpectedBundleID: DefaultBundleID,
		ExecutablePath:   execPath,
		CurrentPID:       4242,
		AttachDMG: func(ctx context.Context, dmgPath, mountPoint string) error {
			srcExec := filepath.Join(mountPoint, "stocksF.app", "Contents", "MacOS", "stocksF")
			if err := os.MkdirAll(filepath.Dir(srcExec), 0o755); err != nil {
				return err
			}
			return os.WriteFile(srcExec, []byte("new-binary-v0.6.0"), 0o755)
		},
		DetachDMG: func(mountPoint string) error {
			detached = true
			return os.RemoveAll(filepath.Join(mountPoint, "stocksF.app"))
		},
		ReadBundle: func(ctx context.Context, appPath string) (string, error) {
			return DefaultBundleID, nil
		},
		CopyBundle: func(ctx context.Context, srcApp, dstApp string) error {
			dstExec := filepath.Join(dstApp, "Contents", "MacOS", "stocksF")
			if err := os.MkdirAll(filepath.Dir(dstExec), 0o755); err != nil {
				return err
			}
			b, err := os.ReadFile(filepath.Join(srcApp, "Contents", "MacOS", "stocksF"))
			if err != nil {
				return err
			}
			return os.WriteFile(dstExec, b, 0o755)
		},
		SpawnReopen: func(appPath string, waitPID int) error {
			reopened = true
			reopenPID = waitPID
			if appPath != currentApp {
				t.Errorf("expected reopen %q, got %q", currentApp, appPath)
			}
			return nil
		},
	})
	if err != nil {
		t.Fatalf("InstallFromDMG failed: %v", err)
	}
	if outcome.Mode != InstallReplaced || !detached || !reopened || reopenPID != 4242 {
		t.Fatalf("unexpected outcome=%+v detached=%v reopened=%v pid=%d", outcome, detached, reopened, reopenPID)
	}
	got, err := os.ReadFile(execPath)
	if err != nil || string(got) != "new-binary-v0.6.0" {
		t.Fatalf("expected replaced binary, got %q err=%v", string(got), err)
	}
}

func TestInstallFromDMGRejectsWrongBundleIDAndPreservesOldApp(t *testing.T) {
	appsDir := t.TempDir()
	currentApp := filepath.Join(appsDir, "stocksF.app")
	execPath := filepath.Join(currentApp, "Contents", "MacOS", "stocksF")
	_ = os.MkdirAll(filepath.Dir(execPath), 0o755)
	_ = os.WriteFile(execPath, []byte("old-binary"), 0o755)

	_, err := InstallFromDMG(context.Background(), "/tmp/fake.dmg", InstallOptions{
		ExpectedBundleID: DefaultBundleID,
		ExecutablePath:   execPath,
		AttachDMG: func(ctx context.Context, dmgPath, mountPoint string) error {
			return os.MkdirAll(filepath.Join(mountPoint, "stocksF.app"), 0o755)
		},
		DetachDMG: func(mountPoint string) error {
			return os.RemoveAll(filepath.Join(mountPoint, "stocksF.app"))
		},
		ReadBundle: func(ctx context.Context, appPath string) (string, error) {
			return "com.malicious.other", nil
		},
	})
	if err == nil || !strings.Contains(err.Error(), "unexpected bundle identifier") {
		t.Fatalf("expected bundle ID mismatch error, got %v", err)
	}
	got, _ := os.ReadFile(execPath)
	if string(got) != "old-binary" {
		t.Fatalf("old app must remain untouched, got %q", string(got))
	}
}

func TestInstallFromDMGFallsBackToOpeningDMGOutsideBundle(t *testing.T) {
	opened := ""
	outcome, err := InstallFromDMG(context.Background(), "/tmp/stocksf-0.6.0.dmg", InstallOptions{
		ExecutablePath: "/tmp/go-build123/exe/stocksF",
		OpenDMG: func(dmgPath string) error {
			opened = dmgPath
			return nil
		},
		AttachDMG: func(ctx context.Context, dmgPath, mountPoint string) error {
			return errors.New("should not mount when falling back to Finder")
		},
	})
	if err != nil {
		t.Fatalf("fallback failed: %v", err)
	}
	if outcome.Mode != InstallOpenedDMG || opened != "/tmp/stocksf-0.6.0.dmg" {
		t.Fatalf("unexpected fallback outcome=%+v opened=%q", outcome, opened)
	}
}

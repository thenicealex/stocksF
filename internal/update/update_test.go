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
	"sync/atomic"
	"testing"
	"time"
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

func TestInstallFromDMGReturnsReplacedOutcomeWhenRelaunchFails(t *testing.T) {
	appsDir := t.TempDir()
	currentApp := filepath.Join(appsDir, "stocksF.app")
	execPath := filepath.Join(currentApp, "Contents", "MacOS", "stocksF")
	if err := os.MkdirAll(filepath.Dir(execPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(execPath, []byte("old-binary"), 0o755); err != nil {
		t.Fatal(err)
	}

	dmgPath := "/tmp/fake.dmg"
	relaunchErr := errors.New("spawn failed")
	outcome, err := InstallFromDMG(context.Background(), dmgPath, InstallOptions{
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
			return relaunchErr
		},
	})
	if !errors.Is(err, relaunchErr) || !strings.Contains(err.Error(), "schedule relaunch") {
		t.Fatalf("expected wrapped relaunch error, got %v", err)
	}
	if outcome.Mode != InstallReplaced || outcome.AppPath != currentApp || outcome.DMGPath != dmgPath {
		t.Fatalf("unexpected outcome on relaunch failure: %+v", outcome)
	}
	got, readErr := os.ReadFile(execPath)
	if readErr != nil || string(got) != "new-binary-v0.6.0" {
		t.Fatalf("expected replaced binary after relaunch failure, got %q err=%v", string(got), readErr)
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

func TestSemVerRejectsEmptyPrerelease(t *testing.T) {
	invalid := []string{
		"0.6.0-",
		"0.6.0-+build.1",
		"0.6.0-rc..1",
		"0.6.0-.rc",
		"0.6.0-rc.",
	}
	for _, raw := range invalid {
		if v, ok := ParseVersion(raw); ok {
			t.Errorf("ParseVersion(%q) = (%+v, true); want false", raw, v)
		}
	}
}

func TestSemVerPrereleaseComparison(t *testing.T) {
	// SemVer 2.0.0 §11.4 precedence chain.
	ordered := []string{
		"1.0.0-alpha",
		"1.0.0-alpha.1",
		"1.0.0-alpha.beta",
		"1.0.0-beta",
		"1.0.0-beta.2",
		"1.0.0-beta.11",
		"1.0.0-rc.1",
		"1.0.0-rc.2",
		"1.0.0-rc.10",
		"1.0.0",
	}
	for i := 0; i < len(ordered); i++ {
		vi, ok := ParseVersion(ordered[i])
		if !ok {
			t.Fatalf("ParseVersion(%q) failed", ordered[i])
		}
		if got := Compare(vi, vi); got != 0 {
			t.Errorf("Compare(%q, %q) = %d; want 0", ordered[i], ordered[i], got)
		}
		for j := i + 1; j < len(ordered); j++ {
			vj, ok := ParseVersion(ordered[j])
			if !ok {
				t.Fatalf("ParseVersion(%q) failed", ordered[j])
			}
			if got := Compare(vi, vj); got != -1 {
				t.Errorf("Compare(%q, %q) = %d; want -1", ordered[i], ordered[j], got)
			}
			if got := Compare(vj, vi); got != 1 {
				t.Errorf("Compare(%q, %q) = %d; want 1", ordered[j], ordered[i], got)
			}
			if !IsNewer(ordered[j], ordered[i]) {
				t.Errorf("IsNewer(%q, %q) = false; want true", ordered[j], ordered[i])
			}
			if IsNewer(ordered[i], ordered[j]) {
				t.Errorf("IsNewer(%q, %q) = true; want false", ordered[i], ordered[j])
			}
		}
	}
}

func TestDownloadAndVerifyIgnoresShortClientTimeout(t *testing.T) {
	payload := []byte("slow-dmg-download-payload-bytes")
	sum := sha256.Sum256(payload)
	sumHex := hex.EncodeToString(sum[:])

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/SHA256SUMS.txt":
			_, _ = w.Write([]byte(sumHex + "  stocksf-0.6.0.dmg\n"))
		case "/stocksf-0.6.0.dmg":
			time.Sleep(150 * time.Millisecond)
			_, _ = w.Write(payload)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	client := &http.Client{
		Transport: srv.Client().Transport,
		Timeout:   50 * time.Millisecond,
	}
	rel := Release{
		Version:      "0.6.0",
		DMGName:      "stocksf-0.6.0.dmg",
		DMGURL:       srv.URL + "/stocksf-0.6.0.dmg",
		DMGSize:      int64(len(payload)),
		ChecksumsURL: srv.URL + "/SHA256SUMS.txt",
	}

	dmgPath, err := DownloadAndVerify(context.Background(), rel, DownloadOptions{
		Client:        client,
		CacheDir:      t.TempDir(),
		AllowInsecure: true,
	})
	if err != nil {
		t.Fatalf("DownloadAndVerify should ignore short client.Timeout, got error: %v", err)
	}
	got, err := os.ReadFile(dmgPath)
	if err != nil || string(got) != string(payload) {
		t.Fatalf("downloaded payload mismatch: got=%q err=%v", string(got), err)
	}
	if client.Timeout != 50*time.Millisecond {
		t.Fatalf("caller client.Timeout was mutated: got %v, want 50ms", client.Timeout)
	}
}

func TestDownloadAndVerifyRejectsHTTPStoHTTPRedirect(t *testing.T) {
	payload := []byte("dmg-bytes")
	sum := sha256.Sum256(payload)
	sumHex := hex.EncodeToString(sum[:])

	var httpHits atomic.Int32
	httpSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		httpHits.Add(1)
		_, _ = w.Write(payload)
	}))
	defer httpSrv.Close()

	t.Run("checksums_redirect", func(t *testing.T) {
		httpHits.Store(0)
		httpsSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, httpSrv.URL+r.URL.Path, http.StatusFound)
		}))
		defer httpsSrv.Close()

		rel := Release{
			Version:      "0.6.0",
			DMGName:      "stocksf-0.6.0.dmg",
			DMGURL:       httpsSrv.URL + "/stocksf-0.6.0.dmg",
			ChecksumsURL: httpsSrv.URL + "/SHA256SUMS.txt",
		}
		_, err := DownloadAndVerify(context.Background(), rel, DownloadOptions{
			Client:   httpsSrv.Client(),
			CacheDir: t.TempDir(),
		})
		if err == nil || !strings.Contains(err.Error(), "refusing redirect to non-HTTPS URL") {
			t.Fatalf("expected non-HTTPS redirect error, got %v", err)
		}
		if httpHits.Load() != 0 {
			t.Fatalf("HTTP target should not have been contacted, got %d hits", httpHits.Load())
		}
	})

	t.Run("dmg_redirect", func(t *testing.T) {
		httpHits.Store(0)
		httpsSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/SHA256SUMS.txt":
				_, _ = w.Write([]byte(sumHex + "  stocksf-0.6.0.dmg\n"))
			case "/stocksf-0.6.0.dmg":
				http.Redirect(w, r, httpSrv.URL+"/stocksf-0.6.0.dmg", http.StatusFound)
			default:
				http.NotFound(w, r)
			}
		}))
		defer httpsSrv.Close()

		rel := Release{
			Version:      "0.6.0",
			DMGName:      "stocksf-0.6.0.dmg",
			DMGURL:       httpsSrv.URL + "/stocksf-0.6.0.dmg",
			ChecksumsURL: httpsSrv.URL + "/SHA256SUMS.txt",
		}
		_, err := DownloadAndVerify(context.Background(), rel, DownloadOptions{
			Client:   httpsSrv.Client(),
			CacheDir: t.TempDir(),
		})
		if err == nil || !strings.Contains(err.Error(), "refusing redirect to non-HTTPS URL") {
			t.Fatalf("expected non-HTTPS redirect error, got %v", err)
		}
		if httpHits.Load() != 0 {
			t.Fatalf("HTTP target should not have been contacted, got %d hits", httpHits.Load())
		}
	})
}

func TestCheckerRejectsHTTPStoHTTPRedirectAndPreservesCustomCheckRedirect(t *testing.T) {
	var httpHits atomic.Int32
	httpSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		httpHits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer httpSrv.Close()

	httpsSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/repos/thenicealex/stocksF/releases/latest" {
			http.Redirect(w, r, httpSrv.URL+"/downgraded", http.StatusFound)
			return
		}
		http.NotFound(w, r)
	}))
	defer httpsSrv.Close()

	chk := &Checker{
		Client:  httpsSrv.Client(),
		APIBase: httpsSrv.URL,
	}
	_, err := chk.Check(context.Background(), "0.5.0")
	if err == nil || !strings.Contains(err.Error(), "refusing redirect to non-HTTPS URL") {
		t.Fatalf("expected non-HTTPS redirect error, got %v", err)
	}
	if httpHits.Load() != 0 {
		t.Fatalf("HTTP target should not have been contacted, got %d hits", httpHits.Load())
	}

	// Verify caller's existing CheckRedirect is preserved on HTTPS -> HTTPS redirects.
	sentinel := errors.New("custom-redirect-denied")
	httpsSelf := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/other", http.StatusFound)
	}))
	defer httpsSelf.Close()

	client := httpsSelf.Client()
	client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		return sentinel
	}
	chkCustom := &Checker{
		Client:  client,
		APIBase: httpsSelf.URL,
	}
	_, err = chkCustom.Check(context.Background(), "0.5.0")
	if !errors.Is(err, sentinel) {
		t.Fatalf("expected custom CheckRedirect sentinel error, got %v", err)
	}
}

func TestInstallFromDMGUsesPrivateRandomizedStagingDir(t *testing.T) {
	appsDir := t.TempDir()
	currentApp := filepath.Join(appsDir, "stocksF.app")
	execPath := filepath.Join(currentApp, "Contents", "MacOS", "stocksF")
	if err := os.MkdirAll(filepath.Dir(execPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(execPath, []byte("old-binary"), 0o755); err != nil {
		t.Fatal(err)
	}

	var observedStageDir string
	var observedStagePerm os.FileMode
	_, err := InstallFromDMG(context.Background(), "/tmp/fake.dmg", InstallOptions{
		ExpectedBundleID: DefaultBundleID,
		ExecutablePath:   execPath,
		CurrentPID:       4242,
		AttachDMG: func(ctx context.Context, dmgPath, mountPoint string) error {
			srcExec := filepath.Join(mountPoint, "stocksF.app", "Contents", "MacOS", "stocksF")
			if err := os.MkdirAll(filepath.Dir(srcExec), 0o755); err != nil {
				return err
			}
			return os.WriteFile(srcExec, []byte("new-binary"), 0o755)
		},
		DetachDMG: func(mountPoint string) error {
			return os.RemoveAll(filepath.Join(mountPoint, "stocksF.app"))
		},
		ReadBundle: func(ctx context.Context, appPath string) (string, error) {
			return DefaultBundleID, nil
		},
		CopyBundle: func(ctx context.Context, srcApp, dstApp string) error {
			observedStageDir = filepath.Dir(dstApp)
			if filepath.Base(dstApp) != "new.app" {
				t.Errorf("expected staged bundle basename new.app, got %q", filepath.Base(dstApp))
			}
			if filepath.Dir(observedStageDir) != appsDir {
				t.Errorf("expected staging dir inside %q, got %q", appsDir, observedStageDir)
			}
			if !strings.HasPrefix(filepath.Base(observedStageDir), ".stocksF-update-") {
				t.Errorf("expected randomized .stocksF-update-* staging dir, got %q", filepath.Base(observedStageDir))
			}
			if fi, serr := os.Stat(observedStageDir); serr == nil {
				observedStagePerm = fi.Mode().Perm()
			}
			dstExec := filepath.Join(dstApp, "Contents", "MacOS", "stocksF")
			if err := os.MkdirAll(filepath.Dir(dstExec), 0o755); err != nil {
				return err
			}
			return os.WriteFile(dstExec, []byte("new-binary"), 0o755)
		},
		SpawnReopen: func(appPath string, waitPID int) error { return nil },
	})
	if err != nil {
		t.Fatalf("InstallFromDMG failed: %v", err)
	}
	if observedStagePerm != 0o700 {
		t.Fatalf("expected staging dir mode 0700, got %04o", observedStagePerm)
	}
	if _, err := os.Stat(observedStageDir); !os.IsNotExist(err) {
		t.Fatalf("expected staging dir %q to be cleaned up, stat err=%v", observedStageDir, err)
	}

	// Verify rollback preserves currentApp and cleans up staging dir on activation failure.
	_, err = InstallFromDMG(context.Background(), "/tmp/fake.dmg", InstallOptions{
		ExpectedBundleID: DefaultBundleID,
		ExecutablePath:   execPath,
		AttachDMG: func(ctx context.Context, dmgPath, mountPoint string) error {
			return os.MkdirAll(filepath.Join(mountPoint, "stocksF.app"), 0o755)
		},
		DetachDMG: func(mountPoint string) error {
			return os.RemoveAll(filepath.Join(mountPoint, "stocksF.app"))
		},
		ReadBundle: func(ctx context.Context, appPath string) (string, error) {
			return DefaultBundleID, nil
		},
		CopyBundle: func(ctx context.Context, srcApp, dstApp string) error {
			// Deliberately do not create dstApp so os.Rename(stagedApp, appPath) fails.
			return nil
		},
		SpawnReopen: func(appPath string, waitPID int) error { return nil },
	})
	if err == nil || !strings.Contains(err.Error(), "activate new app bundle") {
		t.Fatalf("expected activation error, got %v", err)
	}
	got, rerr := os.ReadFile(execPath)
	if rerr != nil || string(got) != "new-binary" {
		t.Fatalf("expected rolled-back app intact, got %q err=%v", string(got), rerr)
	}
	entries, _ := os.ReadDir(appsDir)
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".stocksF-update-") {
			t.Fatalf("leftover staging dir %q after rollback", e.Name())
		}
	}
}

func TestParseSHA256SumsHandlesSpacesInFilename(t *testing.T) {
	validHex := strings.Repeat("a1", 32)
	otherHex := strings.Repeat("b2", 32)

	cases := []struct {
		name   string
		data   string
		target string
		want   string
	}{
		{
			name:   "two spaces with space in filename",
			data:   "# comment\n" + otherHex + "  other.dmg\n" + validHex + "  stocksF 0.6.0.dmg\n",
			target: "stocksF 0.6.0.dmg",
			want:   validHex,
		},
		{
			name:   "binary asterisk marker with space in filename",
			data:   validHex + " *stocksF 0.6.0.dmg\n",
			target: "stocksF 0.6.0.dmg",
			want:   validHex,
		},
		{
			name:   "directory prefix and tab separator",
			data:   strings.ToUpper(validHex) + "\tdist/stocksF 0.6.0.dmg\n",
			target: "stocksF 0.6.0.dmg",
			want:   validHex,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ParseSHA256Sums([]byte(tc.data), tc.target)
			if err != nil {
				t.Fatalf("ParseSHA256Sums failed: %v", err)
			}
			if got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}

	if _, err := ParseSHA256Sums([]byte("deadbeef  stocksF 0.6.0.dmg\n"), "stocksF 0.6.0.dmg"); err == nil || !strings.Contains(err.Error(), "malformed SHA-256") {
		t.Fatalf("expected malformed SHA-256 error, got %v", err)
	}
}

func TestDefaultOpenDMGReturnsErrorOnMissingFile(t *testing.T) {
	missingDMG := filepath.Join(t.TempDir(), "does-not-exist.dmg")
	err := defaultOpenDMG(missingDMG)
	if err == nil {
		t.Fatalf("expected error from defaultOpenDMG(%q), got nil", missingDMG)
	}
}

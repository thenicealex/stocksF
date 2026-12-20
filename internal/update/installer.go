package update

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

const (
	DefaultBundleID = "com.thenicealex.stocksf"

	maxChecksumsBytes = 64 << 10  // 64 KiB
	maxDMGBytes       = 256 << 20 // 256 MiB
	downloadTimeout   = 10 * time.Minute
)

// Progress reports incremental state during download and installation.
type Progress struct {
	Phase      string // "downloading", "verifying", "mounting", "installing", "restarting"
	Downloaded int64
	Total      int64
	Percent    int // 0..100, or -1 when total size is unknown
}

// DownloadOptions configures DownloadAndVerify.
type DownloadOptions struct {
	Client        *http.Client
	CacheDir      string // defaults to os.UserCacheDir()/stocksF/updates
	AllowInsecure bool   // tests only
	OnProgress    func(Progress)
}

// DownloadAndVerify downloads SHA256SUMS.txt and the release DMG, verifies the
// SHA-256 digest, and atomically commits the verified DMG to the cache directory.
func DownloadAndVerify(ctx context.Context, rel Release, opts DownloadOptions) (string, error) {
	if rel.DMGURL == "" || rel.DMGName == "" {
		return "", errors.New("release does not contain a macOS .dmg asset")
	}
	if rel.ChecksumsURL == "" {
		return "", errors.New("release is missing SHA256SUMS.txt; refusing unverified install")
	}
	if !validAssetURL(rel.DMGURL, opts.AllowInsecure) || !validAssetURL(rel.ChecksumsURL, opts.AllowInsecure) {
		return "", errors.New("refusing non-HTTPS release asset URL")
	}

	dmgName := filepath.Base(rel.DMGName)
	if dmgName == "." || dmgName == ".." || !strings.HasSuffix(strings.ToLower(dmgName), ".dmg") {
		return "", fmt.Errorf("invalid dmg filename %q", rel.DMGName)
	}

	cacheDir := opts.CacheDir
	if cacheDir == "" {
		base, err := os.UserCacheDir()
		if err != nil {
			return "", fmt.Errorf("resolve cache dir: %w", err)
		}
		cacheDir = filepath.Join(base, "stocksF", "updates")
	}
	if err := os.MkdirAll(cacheDir, 0o700); err != nil {
		return "", fmt.Errorf("create update cache dir: %w", err)
	}

	dlClient := cloneClientWithRedirectPolicy(opts.Client, opts.AllowInsecure)
	dlClient.Timeout = 0

	dlCtx, cancel := context.WithTimeout(ctx, downloadTimeout)
	defer cancel()

	// 1. Fetch expected SHA-256 checksum first.
	expectedHash, err := fetchExpectedSHA256(dlCtx, dlClient, rel.ChecksumsURL, dmgName)
	if err != nil {
		return "", err
	}

	finalPath := filepath.Join(cacheDir, dmgName)
	// Fast path: if already cached and matches expected SHA-256, reuse it.
	if existingHash, err := hashFileSHA256(finalPath); err == nil && existingHash == expectedHash {
		reportProgress(opts.OnProgress, Progress{Phase: "verifying", Downloaded: rel.DMGSize, Total: rel.DMGSize, Percent: 100})
		return finalPath, nil
	}

	// 2. Stream DMG to a temporary .part file while computing SHA-256.
	partFile, err := os.CreateTemp(cacheDir, "."+dmgName+".*.part")
	if err != nil {
		return "", fmt.Errorf("create temp dmg: %w", err)
	}
	partPath := partFile.Name()
	cleanupPart := true
	defer func() {
		if cleanupPart {
			_ = partFile.Close()
			_ = os.Remove(partPath)
		}
	}()

	req, err := http.NewRequestWithContext(dlCtx, http.MethodGet, rel.DMGURL, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "stocksF-updater")
	resp, err := dlClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("download dmg: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("download dmg returned HTTP %d", resp.StatusCode)
	}

	total := resp.ContentLength
	if total <= 0 {
		total = rel.DMGSize
	}

	hasher := sha256.New()
	limited := io.LimitReader(resp.Body, maxDMGBytes+1)
	buf := make([]byte, 32*1024)
	var downloaded int64
	lastPct := -2
	lastEmit := time.Time{}

	for {
		n, rerr := limited.Read(buf)
		if n > 0 {
			downloaded += int64(n)
			if downloaded > maxDMGBytes {
				return "", fmt.Errorf("dmg exceeds %d MiB safety limit", maxDMGBytes/(1<<20))
			}
			if _, werr := partFile.Write(buf[:n]); werr != nil {
				return "", fmt.Errorf("write dmg: %w", werr)
			}
			_, _ = hasher.Write(buf[:n])

			pct := -1
			if total > 0 {
				pct = int(downloaded * 100 / total)
				if pct > 100 {
					pct = 100
				}
			}
			now := time.Now()
			if pct != lastPct || now.Sub(lastEmit) >= 120*time.Millisecond {
				lastPct = pct
				lastEmit = now
				reportProgress(opts.OnProgress, Progress{
					Phase:      "downloading",
					Downloaded: downloaded,
					Total:      total,
					Percent:    pct,
				})
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			return "", fmt.Errorf("read dmg stream: %w", rerr)
		}
	}

	if err := partFile.Close(); err != nil {
		return "", fmt.Errorf("close dmg: %w", err)
	}

	reportProgress(opts.OnProgress, Progress{Phase: "verifying", Downloaded: downloaded, Total: total, Percent: 100})
	actualHash := hex.EncodeToString(hasher.Sum(nil))
	if !strings.EqualFold(actualHash, expectedHash) {
		return "", fmt.Errorf("SHA-256 mismatch: expected %s, got %s", expectedHash[:12], actualHash[:12])
	}

	if err := os.Rename(partPath, finalPath); err != nil {
		return "", fmt.Errorf("commit verified dmg: %w", err)
	}
	cleanupPart = false
	return finalPath, nil
}

func fetchExpectedSHA256(ctx context.Context, client *http.Client, checksumsURL, dmgName string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, checksumsURL, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "stocksF-updater")
	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("fetch SHA256SUMS.txt: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("fetch SHA256SUMS.txt returned HTTP %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxChecksumsBytes))
	if err != nil {
		return "", fmt.Errorf("read SHA256SUMS.txt: %w", err)
	}
	return ParseSHA256Sums(data, dmgName)
}

// ParseSHA256Sums extracts the 64-hex SHA-256 digest matching targetName.
func ParseSHA256Sums(data []byte, targetName string) (string, error) {
	target := filepath.Base(strings.TrimSpace(targetName))
	sc := bufio.NewScanner(bytes.NewReader(data))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		sep := strings.IndexAny(line, " \t")
		if sep <= 0 {
			continue
		}
		sum := strings.ToLower(line[:sep])
		rest := strings.TrimLeft(line[sep:], " \t")
		file := strings.TrimPrefix(rest, "*")
		if file == "" || filepath.Base(file) != target {
			continue
		}
		if len(sum) != 64 {
			return "", fmt.Errorf("malformed SHA-256 digest for %s", target)
		}
		if _, err := hex.DecodeString(sum); err != nil {
			return "", fmt.Errorf("invalid hex SHA-256 digest for %s", target)
		}
		return sum, nil
	}
	return "", fmt.Errorf("no SHA-256 entry found for %s", target)
}

func hashFileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func validAssetURL(raw string, allowInsecure bool) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return false
	}
	if u.Scheme == "https" {
		return true
	}
	return allowInsecure && u.Scheme == "http"
}

func cloneClientWithRedirectPolicy(base *http.Client, allowInsecure bool) *http.Client {
	if base == nil {
		base = http.DefaultClient
	}
	cloned := *base
	prevCheck := base.CheckRedirect
	cloned.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if !validAssetURL(req.URL.String(), allowInsecure) {
			return fmt.Errorf("refusing redirect to non-HTTPS URL %q", req.URL.Redacted())
		}
		if prevCheck != nil {
			return prevCheck(req, via)
		}
		if len(via) >= 10 {
			return errors.New("stopped after 10 redirects")
		}
		return nil
	}
	return &cloned
}

func reportProgress(fn func(Progress), p Progress) {
	if fn != nil {
		fn(p)
	}
}

// ---- macOS .app self-replacement & relaunch --------------------------------

// InstallMode describes how an update was applied.
const (
	InstallReplaced  = "replaced"
	InstallOpenedDMG = "opened_dmg"
)

// InstallOutcome reports whether the running .app was replaced in-place or
// whether the verified DMG was opened in Finder as a safe fallback.
type InstallOutcome struct {
	Mode    string // InstallReplaced or InstallOpenedDMG
	AppPath string
	DMGPath string
}

// InstallOptions controls InstallFromDMG and exposes hooks for unit tests.
type InstallOptions struct {
	ExpectedBundleID string
	ExecutablePath   string // defaults to os.Executable()
	CurrentPID       int    // defaults to os.Getpid()
	OnProgress       func(Progress)

	// Command hooks (default to macOS system tools).
	AttachDMG   func(ctx context.Context, dmgPath, mountPoint string) error
	DetachDMG   func(mountPoint string) error
	ReadBundle  func(ctx context.Context, appPath string) (string, error)
	CopyBundle  func(ctx context.Context, srcApp, dstApp string) error
	OpenDMG     func(dmgPath string) error
	SpawnReopen func(appPath string, waitPID int) error
}

// AppBundleFromExecutable locates the enclosing *.app bundle for an executable path.
// Returns ("", false) when running outside an .app bundle (e.g. `go run` or tests).
func AppBundleFromExecutable(execPath string) (string, bool) {
	clean := filepath.Clean(execPath)
	parts := strings.Split(clean, string(filepath.Separator))
	for i := len(parts) - 1; i >= 0; i-- {
		if strings.HasSuffix(parts[i], ".app") {
			bundle := filepath.Join(parts[:i+1]...)
			if strings.HasPrefix(clean, string(filepath.Separator)) {
				bundle = string(filepath.Separator) + bundle
			}
			// Must be inside Contents/MacOS/<bin>
			expectedPrefix := filepath.Join(bundle, "Contents", "MacOS") + string(filepath.Separator)
			if strings.HasPrefix(clean, expectedPrefix) {
				return bundle, true
			}
		}
	}
	return "", false
}

// CanReplaceInPlace reports whether appPath is a writable, non-translocated
// .app bundle that can be replaced atomically in place.
func CanReplaceInPlace(appPath string) bool {
	if appPath == "" || !strings.HasSuffix(appPath, ".app") {
		return false
	}
	// Refuse macOS App Translocation and mounted read-only volumes.
	if strings.Contains(appPath, "/AppTranslocation/") || strings.HasPrefix(appPath, "/Volumes/") {
		return false
	}
	parent := filepath.Dir(appPath)
	f, err := os.CreateTemp(parent, ".stocksf-writecheck-*")
	if err != nil {
		return false
	}
	name := f.Name()
	_ = f.Close()
	_ = os.Remove(name)
	return true
}

// InstallFromDMG mounts a verified DMG, validates the inner stocksF.app bundle
// identifier, atomically replaces the running .app bundle, and spawns a
// detached relauncher. When the current process is not running from a writable
// .app bundle (e.g. dev build or App Translocation), it safely falls back to
// opening the DMG in Finder.
func InstallFromDMG(ctx context.Context, dmgPath string, opts InstallOptions) (InstallOutcome, error) {
	expectedID := opts.ExpectedBundleID
	if expectedID == "" {
		expectedID = DefaultBundleID
	}
	execPath := opts.ExecutablePath
	if execPath == "" {
		var err error
		execPath, err = os.Executable()
		if err != nil {
			return InstallOutcome{}, fmt.Errorf("locate executable: %w", err)
		}
		if resolved, rerr := filepath.EvalSymlinks(execPath); rerr == nil {
			execPath = resolved
		}
	}
	pid := opts.CurrentPID
	if pid <= 0 {
		pid = os.Getpid()
	}

	attachFn := opts.AttachDMG
	if attachFn == nil {
		attachFn = defaultAttachDMG
	}
	detachFn := opts.DetachDMG
	if detachFn == nil {
		detachFn = defaultDetachDMG
	}
	readBundleFn := opts.ReadBundle
	if readBundleFn == nil {
		readBundleFn = defaultReadBundleID
	}
	copyBundleFn := opts.CopyBundle
	if copyBundleFn == nil {
		copyBundleFn = defaultCopyBundle
	}
	openDMGFn := opts.OpenDMG
	if openDMGFn == nil {
		openDMGFn = defaultOpenDMG
	}
	reopenFn := opts.SpawnReopen
	if reopenFn == nil {
		reopenFn = defaultSpawnReopen
	}

	appPath, inBundle := AppBundleFromExecutable(execPath)
	if !inBundle || !CanReplaceInPlace(appPath) {
		if err := openDMGFn(dmgPath); err != nil {
			return InstallOutcome{}, fmt.Errorf("open verified dmg: %w", err)
		}
		return InstallOutcome{
			Mode:    InstallOpenedDMG,
			AppPath: appPath,
			DMGPath: dmgPath,
		}, nil
	}

	reportProgress(opts.OnProgress, Progress{Phase: "mounting", Percent: 100})
	mountDir, err := os.MkdirTemp("", "stocksf-dmg-*")
	if err != nil {
		return InstallOutcome{}, fmt.Errorf("create mount point: %w", err)
	}
	defer func() {
		_ = detachFn(mountDir)
		_ = os.Remove(mountDir)
	}()

	if err := attachFn(ctx, dmgPath, mountDir); err != nil {
		return InstallOutcome{}, fmt.Errorf("mount dmg: %w", err)
	}

	srcApp, err := findAppInDir(mountDir)
	if err != nil {
		return InstallOutcome{}, err
	}

	bundleID, err := readBundleFn(ctx, srcApp)
	if err != nil {
		return InstallOutcome{}, fmt.Errorf("verify bundle identifier: %w", err)
	}
	if strings.TrimSpace(bundleID) != expectedID {
		return InstallOutcome{}, fmt.Errorf("unexpected bundle identifier %q (expected %q)", bundleID, expectedID)
	}

	reportProgress(opts.OnProgress, Progress{Phase: "installing", Percent: 100})
	parentDir := filepath.Dir(appPath)
	stageDir, err := os.MkdirTemp(parentDir, ".stocksF-update-*")
	if err != nil {
		return InstallOutcome{}, fmt.Errorf("create staging dir: %w", err)
	}
	defer func() {
		_ = os.RemoveAll(stageDir)
	}()

	stagedApp := filepath.Join(stageDir, "new.app")
	backupApp := filepath.Join(stageDir, "old.app")

	if err := copyBundleFn(ctx, srcApp, stagedApp); err != nil {
		return InstallOutcome{}, fmt.Errorf("stage new app bundle: %w", err)
	}

	// Atomic swap with rollback on failure.
	if err := os.Rename(appPath, backupApp); err != nil {
		return InstallOutcome{}, fmt.Errorf("backup existing app bundle: %w", err)
	}
	if err := os.Rename(stagedApp, appPath); err != nil {
		_ = os.Rename(backupApp, appPath)
		return InstallOutcome{}, fmt.Errorf("activate new app bundle: %w", err)
	}

	outcome := InstallOutcome{
		Mode:    InstallReplaced,
		AppPath: appPath,
		DMGPath: dmgPath,
	}
	reportProgress(opts.OnProgress, Progress{Phase: "restarting", Percent: 100})
	if err := reopenFn(appPath, pid); err != nil {
		return outcome, fmt.Errorf("schedule relaunch: %w", err)
	}

	return outcome, nil
}

func findAppInDir(dir string) (string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", fmt.Errorf("scan mounted dmg: %w", err)
	}
	for _, e := range entries {
		if e.IsDir() && strings.HasSuffix(e.Name(), ".app") {
			return filepath.Join(dir, e.Name()), nil
		}
	}
	return "", errors.New("mounted dmg does not contain a .app bundle")
}

func defaultAttachDMG(ctx context.Context, dmgPath, mountPoint string) error {
	cmd := exec.CommandContext(ctx, "hdiutil", "attach", "-nobrowse", "-readonly", "-quiet", "-mountpoint", mountPoint, dmgPath)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("%w: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func defaultDetachDMG(mountPoint string) error {
	cmd := exec.Command("hdiutil", "detach", "-force", "-quiet", mountPoint)
	return cmd.Run()
}

func defaultReadBundleID(ctx context.Context, appPath string) (string, error) {
	plist := filepath.Join(appPath, "Contents", "Info.plist")
	cmd := exec.CommandContext(ctx, "/usr/libexec/PlistBuddy", "-c", "Print :CFBundleIdentifier", plist)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("%w: %s", err, strings.TrimSpace(string(out)))
	}
	return strings.TrimSpace(string(out)), nil
}

func defaultCopyBundle(ctx context.Context, srcApp, dstApp string) error {
	cmd := exec.CommandContext(ctx, "ditto", srcApp, dstApp)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("%w: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func defaultOpenDMG(dmgPath string) error {
	out, err := exec.Command("open", dmgPath).CombinedOutput()
	if err != nil {
		if msg := strings.TrimSpace(string(out)); msg != "" {
			return fmt.Errorf("%w: %s", err, msg)
		}
		return err
	}
	return nil
}

// defaultSpawnReopen launches a detached process that waits for the current
// stocksF PID to exit (up to 15s) and then opens the updated .app bundle.
func defaultSpawnReopen(appPath string, waitPID int) error {
	script := `pid="$1"; app="$2"; i=0; while kill -0 "$pid" 2>/dev/null && [ "$i" -lt 150 ]; do sleep 0.1; i=$((i+1)); done; open -n "$app"`
	cmd := exec.Command("/bin/sh", "-c", script, "_", fmt.Sprintf("%d", waitPID), appPath)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	return cmd.Start()
}

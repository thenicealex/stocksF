#!/usr/bin/env bash
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT_DIR"

SKIP_TESTS=0
SIGN_IDENTITY=""
while [[ $# -gt 0 ]]; do
  case "$1" in
    --skip-tests)
      SKIP_TESTS=1
      shift
      ;;
    --sign)
      if [[ $# -lt 2 || -z "$2" || "$2" == -* ]]; then
        echo "ERROR: --sign requires a non-empty signing identity argument" >&2
        echo "Usage: $0 [--skip-tests] [--sign <identity>]" >&2
        exit 1
      fi
      SIGN_IDENTITY="$2"
      shift 2
      ;;
    *)
      echo "Usage: $0 [--skip-tests] [--sign <identity>]" >&2
      exit 1
      ;;
  esac
done

echo "==> stocksF macOS Universal Release Build"

if [[ ! -f resources/icon.png || ! -f resources/icon.icns || ! -f resources/menubar-template@2x.png ]]; then
  echo "==> Generating icons..."
  go run scripts/gen_icons.go
fi

if [[ "$SKIP_TESTS" -eq 0 ]]; then
  echo "==> Running unit tests (CGO_ENABLED=0)..."
  CGO_ENABLED=0 go test ./...
  echo "==> Running MyGo vet..."
  go tool mygo vet .
fi

BUILD_ARGS=(-platform darwin/universal)
if [[ -n "$SIGN_IDENTITY" ]]; then
  BUILD_ARGS+=(-sign "$SIGN_IDENTITY")
fi

echo "==> Building universal macOS .app and .dmg (arm64 + amd64)..."
CGO_ENABLED=0 go tool mygo build "${BUILD_ARGS[@]}"

OUT_DIR="build/darwin-universal"
APP_BUNDLE="$OUT_DIR/stocksF.app"
APP_BIN="$APP_BUNDLE/Contents/MacOS/stocksF"
PLIST="$APP_BUNDLE/Contents/Info.plist"
ICNS="$APP_BUNDLE/Contents/Resources/AppIcon.icns"

echo "==> Verifying bundle artifacts..."

if [[ ! -x "$APP_BIN" ]]; then
  echo "ERROR: missing universal binary at $APP_BIN" >&2
  exit 1
fi

ARCHS="$(lipo -archs "$APP_BIN")"
echo "    Architectures: $ARCHS"
if [[ "$ARCHS" != *"arm64"* || "$ARCHS" != *"x86_64"* ]]; then
  echo "ERROR: expected universal arm64 + x86_64 binary, got: $ARCHS" >&2
  exit 1
fi

LSUI="$(/usr/libexec/PlistBuddy -c 'Print :LSUIElement' "$PLIST" 2>/dev/null || true)"
echo "    LSUIElement:   $LSUI"
if [[ "$LSUI" != "true" ]]; then
  echo "ERROR: Info.plist must declare LSUIElement=true, got: $LSUI" >&2
  exit 1
fi

if [[ ! -s "$ICNS" ]]; then
  echo "ERROR: missing bundle icon at $ICNS" >&2
  exit 1
fi
echo "    Bundle icon:   $ICNS ($(du -h "$ICNS" | awk '{print $1}'))"

ICON_FILE="$(/usr/libexec/PlistBuddy -c 'Print :CFBundleIconFile' "$PLIST" 2>/dev/null || true)"
echo "    Icon plist:    $ICON_FILE"
if [[ "$ICON_FILE" != "AppIcon.icns" ]]; then
  echo "ERROR: Info.plist CFBundleIconFile must be AppIcon.icns, got: $ICON_FILE" >&2
  exit 1
fi

EXPECTED_VERSION="$(python3 -c 'import json; print(json.load(open("mygo.json"))["version"])')"
PLIST_VERSION="$(/usr/libexec/PlistBuddy -c 'Print :CFBundleShortVersionString' "$PLIST" 2>/dev/null || true)"
echo "    Version:       $PLIST_VERSION (expected $EXPECTED_VERSION)"
if [[ "$PLIST_VERSION" != "$EXPECTED_VERSION" ]]; then
  echo "ERROR: Info.plist CFBundleShortVersionString ($PLIST_VERSION) does not match mygo.json version ($EXPECTED_VERSION)" >&2
  exit 1
fi

codesign --verify --deep --strict "$APP_BUNDLE"
echo "    Codesign:      OK"
if [[ -n "$SIGN_IDENTITY" && "$SIGN_IDENTITY" != "-" ]]; then
  CODESIGN_INFO="$(codesign -dvv "$APP_BUNDLE" 2>&1)"
  if [[ "$CODESIGN_INFO" != *"Authority="* ]]; then
    echo "ERROR: expected signed bundle to contain Authority= in codesign -dvv output" >&2
    exit 1
  fi
  echo "    Authority:     verified"
fi

DMG_FILE="$OUT_DIR/stocksf-${EXPECTED_VERSION}.dmg"
if [[ ! -f "$DMG_FILE" ]]; then
  DMG_FILE="$(ls -t "$OUT_DIR"/stocksf-*.dmg 2>/dev/null | head -n 1 || true)"
fi
if [[ -z "$DMG_FILE" || ! -f "$DMG_FILE" ]]; then
  echo "ERROR: expected packaged DMG in $OUT_DIR/stocksf-*.dmg" >&2
  exit 1
fi

echo "==> Verifying DMG integrity..."
hdiutil verify "$DMG_FILE"

BIN_SIZE="$(du -h "$APP_BIN" | awk '{print $1}')"
APP_SIZE="$(du -sh "$APP_BUNDLE" | awk '{print $1}')"
DMG_SIZE="$(du -h "$DMG_FILE" | awk '{print $1}')"

cat <<EOF

==> Release build complete!
    Universal binary: $APP_BIN ($BIN_SIZE) [$ARCHS]
    App bundle:       $APP_BUNDLE ($APP_SIZE)
    Disk image:       $DMG_FILE ($DMG_SIZE)

==> Verification steps:
    1. Launch the packaged menu bar app:
       open "$APP_BUNDLE"
    2. Confirm it appears in the macOS menu bar with no Dock icon (LSUIElement=true).
    3. Toggle the flyout via tray click or ⌘⇧M, verify live crypto streaming & 0 errors.
    4. Mount and inspect the installer disk image:
       open "$DMG_FILE"
EOF

#!/bin/sh
set -eu

BINARY=""
INSTALL_DIR="${HOME}/.local/bin"
UPDATE_SHELL_RC=0
VERIFY=0
UNINSTALL=0
RC_FILE=""

MARK_START="# >>> kdown PATH >>>"
MARK_END="# <<< kdown PATH <<<"

usage() {
  cat <<'EOF'
Usage: install-kdown.sh [options]
  --binary PATH        Source binary (e.g. kdown-darwin-arm64 or kdown-linux-amd64)
  --install-dir DIR    Per-user install dir (default: $HOME/.local/bin)
  --update-shell-rc    Optional: add/remove guarded PATH block in shell rc
  --rc-file PATH       Override shell rc file (default: ~/.zshrc on macOS, ~/.profile elsewhere)
  --verify             Verify installed $INSTALL_DIR/kdown --version returns JSON ok:true
  --uninstall          Remove $INSTALL_DIR/kdown (and guarded rc block if --update-shell-rc)
EOF
}

while [ "$#" -gt 0 ]; do
  case "$1" in
    --binary) BINARY="$2"; shift 2 ;;
    --install-dir) INSTALL_DIR="$2"; shift 2 ;;
    --update-shell-rc) UPDATE_SHELL_RC=1; shift ;;
    --rc-file) RC_FILE="$2"; shift 2 ;;
    --verify) VERIFY=1; shift ;;
    --uninstall) UNINSTALL=1; shift ;;
    -h|--help) usage; exit 0 ;;
    *) echo "Unknown option: $1" >&2; usage >&2; exit 2 ;;
  esac
done

if [ -z "$RC_FILE" ]; then
  if [ "$(uname -s 2>/dev/null || echo unknown)" = "Darwin" ]; then
    RC_FILE="${HOME}/.zshrc"
  else
    RC_FILE="${HOME}/.profile"
  fi
fi

TARGET="${INSTALL_DIR}/kdown"

remove_rc_block() {
  [ -f "$RC_FILE" ] || return 0
  tmp_rc="$(mktemp "${RC_FILE}.kdown.XXXXXX")"
  awk -v s="$MARK_START" -v e="$MARK_END" '
    $0 == s { skip = 1; next }
    $0 == e { skip = 0; next }
    !skip { print }
  ' "$RC_FILE" > "$tmp_rc"
  mv "$tmp_rc" "$RC_FILE"
}

add_rc_block() {
  remove_rc_block
  {
    echo "$MARK_START"
    echo "export PATH=\"${INSTALL_DIR}:\$PATH\""
    echo "$MARK_END"
  } >> "$RC_FILE"
  echo "Updated shell rc: $RC_FILE"
}

if [ "$UNINSTALL" -eq 1 ]; then
  if [ -f "$TARGET" ]; then
    rm -f "$TARGET"
    echo "Removed: $TARGET"
  fi
  rmdir "$INSTALL_DIR" 2>/dev/null || true
  if [ "$UPDATE_SHELL_RC" -eq 1 ]; then
    remove_rc_block
  fi
  exit 0
fi

if [ -n "$BINARY" ]; then
  if [ ! -f "$BINARY" ]; then
    echo "Source binary not found: $BINARY" >&2
    exit 1
  fi
  mkdir -p "$INSTALL_DIR"
  TMP_BIN="$(mktemp "${INSTALL_DIR}/.kdown.XXXXXX")"
  cp "$BINARY" "$TMP_BIN"
  chmod 755 "$TMP_BIN"
  mv -f "$TMP_BIN" "$TARGET"
  echo "Installed: $TARGET"
fi

if [ "$UPDATE_SHELL_RC" -eq 1 ]; then
  add_rc_block
fi

if [ "$VERIFY" -eq 1 ] || [ -n "$BINARY" ]; then
  if [ ! -x "$TARGET" ]; then
    echo "Installed binary missing or not executable: $TARGET" >&2
    exit 1
  fi
  VER_OUT="$("$TARGET" --version)"
  case "$VER_OUT" in
    *'"ok":true'*'"name":"kdown"'*) echo "Verified: $TARGET" ;;
    *) echo "Unexpected kdown --version output: $VER_OUT" >&2; exit 1 ;;
  esac
fi

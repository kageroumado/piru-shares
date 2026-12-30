#!/bin/bash
# Build piru-shares and replace the binary running on a Linux server, keeping the previous one
# beside it as piru-shares.prev. The binary is staged in a directory only the ssh user can read
# and write, and deploy/install.sh restores the previous binary if the restarted service is not
# healthy. First-time setup (the unit, the reverse proxy) is in README.md, "Run your own".
#
#   SHARES_SSH=user@host deploy/deploy.sh
#
#   SHARES_SSH     the server, as ssh takes it (required); the user needs sudo there
#   SHARES_GOARCH  the server's architecture (default amd64)
#   HEALTH_URL    the server's health URL as the server reaches it
#                 (default http://127.0.0.1:8789/api/s/health)
#   OUT           where the binary is built (default: a new temporary directory)
#
# Roll back by hand, on the server:
#   sudo install -m 755 /usr/local/bin/piru-shares.prev /usr/local/bin/piru-shares && sudo systemctl restart piru-shares
set -euo pipefail

SERVER="${SHARES_SSH:?set SHARES_SSH to the server, as in SHARES_SSH=user@host}"
GOARCH="${SHARES_GOARCH:-amd64}"
REPO="$(cd "$(dirname "$0")/.." && pwd)"

if [ -n "$(git -C "$REPO" status --porcelain)" ]; then
    echo "refusing to deploy: the working tree has uncommitted changes" >&2
    exit 1
fi

OUT="${OUT:-$(mktemp -d)}"
mkdir -p "$OUT"
BIN="$OUT/piru-shares-linux-$GOARCH"

echo "-> Testing"
(cd "$REPO" && go test -race ./...)

echo "-> Building $(git -C "$REPO" rev-parse --short HEAD) for linux/$GOARCH"
(cd "$REPO" && GOOS=linux GOARCH="$GOARCH" CGO_ENABLED=0 go build -trimpath -o "$BIN" ./cmd/piru-shares)

STAGE_DIR=".piru-shares-deploy" # relative to the ssh user's home

echo "-> Uploading"
ssh "$SERVER" "install -d -m 700 $STAGE_DIR"
scp "$BIN" "$SERVER:$STAGE_DIR/piru-shares"
scp "$REPO/deploy/install.sh" "$SERVER:$STAGE_DIR/install.sh"

echo "-> Installing and restarting (the previous binary is restored if the health check fails)"
ssh "$SERVER" "HEALTH_URL='${HEALTH_URL:-}' bash $STAGE_DIR/install.sh $STAGE_DIR/piru-shares"

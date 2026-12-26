#!/usr/bin/env bash
set -euo pipefail

COMMIT_FILE="/var/lib/experienceai-deploy/commit"
HEALTH_URL="http://127.0.0.1:8080/healthz"
LOG_FILE="/var/log/experienceai-bridge/bridge.jsonl"
DEPLOY_SERVICE="experienceai-deploy.service"
DEPLOY_TIMER="experienceai-deploy.timer"
BRIDGE_SERVICE="experienceai-bridge.service"

SHOW_LOGS=true
SHOW_STATUS=false

usage() {
    cat <<'EOF'
Usage: deploy-server.sh [OPTIONS]

Triggers experienceai-deploy.service, reports deployed commit, verifies /healthz,
and tails live bridge logs.

Options:
  --no-logs    Exit after health check instead of tailing logs
  --status     Show brief systemd status for experienceai-bridge.service
  -h, --help   Show this help message and exit
EOF
}

for arg in "$@"; do
    case "$arg" in
        --no-logs)
            SHOW_LOGS=false
            ;;
        --status)
            SHOW_STATUS=true
            ;;
        -h|--help)
            usage
            exit 0
            ;;
        *)
            echo "Unknown option: $arg" >&2
            usage >&2
            exit 2
            ;;
    esac
done

SUDO=""
if [[ "${EUID:-$(id -u)}" -ne 0 ]]; then
    SUDO="sudo"
fi

read_commit() {
    if [[ -r "$COMMIT_FILE" ]]; then
        tr -d '[:space:]' < "$COMMIT_FILE"
    else
        echo ""
    fi
}

echo "=== ExperienceAI Server Deploy ==="

BEFORE_COMMIT="$(read_commit)"
if [[ -n "$BEFORE_COMMIT" ]]; then
    echo "Before : $BEFORE_COMMIT"
fi

echo "[step] Resetting and starting $DEPLOY_SERVICE..."
$SUDO systemctl reset-failed "$DEPLOY_SERVICE" || true
$SUDO systemctl start "$DEPLOY_SERVICE"
$SUDO systemctl start "$DEPLOY_TIMER"

AFTER_COMMIT="$(read_commit)"
if [[ -n "$AFTER_COMMIT" ]]; then
    echo "After  : $AFTER_COMMIT"
else
    echo "After  : (unknown — $COMMIT_FILE not readable)"
fi

if [[ -n "$BEFORE_COMMIT" && -n "$AFTER_COMMIT" && "$BEFORE_COMMIT" == "$AFTER_COMMIT" ]]; then
    echo "Note: deployed commit did not change ($AFTER_COMMIT). Make sure Windows pushed to origin/main first."
fi

echo "[step] Checking health at $HEALTH_URL..."
curl --retry 5 --retry-connrefused --retry-delay 2 -fsS "$HEALTH_URL"
echo

if [[ "$SHOW_STATUS" == true ]]; then
    echo "[step] Bridge service status:"
    $SUDO systemctl --no-pager --lines=5 status "$BRIDGE_SERVICE" || true
fi

if [[ "$SHOW_LOGS" == true ]]; then
    echo "[step] Tailing $LOG_FILE (Ctrl+C to stop)..."
    exec tail -n 0 -f "$LOG_FILE"
fi

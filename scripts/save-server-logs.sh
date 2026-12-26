#!/usr/bin/env bash
set -euo pipefail

OUT_DIR="/var/log/experienceai-bridge/exports"
LOG_FILE="/var/log/experienceai-bridge/bridge.jsonl"
COMMIT_FILE="/var/lib/experienceai-deploy/commit"
LIMIT=50

while [[ $# -gt 0 ]]; do
    case "$1" in
        --out)
            OUT_DIR="$2"
            shift 2
            ;;
        --limit)
            LIMIT="$2"
            shift 2
            ;;
        -h|--help)
            echo "Usage: save-server-logs.sh [--out DIR] [--limit N]"
            exit 0
            ;;
        *)
            echo "Unknown option: $1" >&2
            exit 2
            ;;
    esac
done

mkdir -p "$OUT_DIR"
STAMP="$(date -u +%Y%m%d-%H%M%S)"
VERSION="unknown"
if [[ -r "$COMMIT_FILE" ]]; then
    VERSION="$(tr -d '[:space:]' < "$COMMIT_FILE" | cut -c1-8)"
fi

JSONL_OUT="$OUT_DIR/bridge-$VERSION-$STAMP.jsonl"
MD_OUT="$OUT_DIR/inspector-$VERSION-$STAMP.md"
TXT_OUT="$OUT_DIR/summary-$VERSION-$STAMP.txt"

if [[ ! -r "$LOG_FILE" ]]; then
    echo "Log file not readable: $LOG_FILE" >&2
    exit 1
fi

if command -v python3 >/dev/null 2>&1; then
    python3 - "$LOG_FILE" "$JSONL_OUT" "$MD_OUT" "$TXT_OUT" "$VERSION" "$LIMIT" <<'PYEOF'
import json, re, sys
from collections import OrderedDict

log_file, jsonl_out, md_out, txt_out, version, limit_str = sys.argv[1:7]
limit = int(limit_str)

def sanitize(text, max_len=200):
    if not text:
        return ""
    s = str(text).strip()
    s = re.sub(r'(?i)Bearer\s+[A-Za-z0-9._\-+/=]{8,}', 'Bearer [redacted]', s)
    s = re.sub(r'\b(?:AIza[0-9A-Za-z\-_]{20,}|sk-[0-9A-Za-z\-_]{16,}|gh[pousr]_[0-9A-Za-z]{20,})\b', '[redacted_key]', s)
    s = re.sub(r'(?i)(password|passcode|api[_-]?key|secret|token)\s*[:=]\s*["\']?[^\s"\',;]{3,}["\']?', r'\1=[redacted]', s)
    s = re.sub(r'[A-Za-z0-9._%+\-]+@[A-Za-z0-9.\-]+\.[A-Za-z]{2,}', '[email]', s)
    s = re.sub(r'\b[0-9a-fA-F]{32,}\b', '[token]', s)
    s = ' '.join(s.split())
    return s[:max_len] if max_len > 0 else s

tasks = OrderedDict()
kept_lines = []
with open(log_file, 'r', encoding='utf-8', errors='replace') as f:
    for line in f:
        t = line.strip()
        if not t.startswith('{'):
            continue
        try:
            obj = json.loads(t)
        except Exception:
            continue
        kept_lines.append(json.dumps(obj))
        tid = obj.get('task_id')
        if not tid:
            continue
        g = tasks.setdefault(tid, {
            'task_id': tid, 'version': version, 'status': 'completed',
            'duration_ms': 0, 'net_ms': 0, 'ai_ms': 0, 'ai_calls': 0,
            'tokens': 0, 'wasted': 0, 'repeated': 0, 'steps': [], 'seen': {}
        })
        ev = obj.get('event')
        if ev == 'browser_operation':
            op = obj.get('operation', '')
            ok = bool(obj.get('ok'))
            dur = int(obj.get('latency_ms') or 0)
            net = int(obj.get('transport_ms') or 0)
            obs = sanitize(obj.get('message', ''), 120)
            key = f"{op}|{obj.get('expected_outcome','')}"
            rep = key in g['seen'] and (g['seen'][key] == obs or not ok)
            if rep:
                g['repeated'] += 1
            g['seen'][key] = obs
            g['net_ms'] += net
            g['steps'].append((ok, op, dur, net, rep))
        elif ev in ('browser_planner_attempt', 'browser_decision_attempt'):
            g['ai_calls'] += 1
            g['ai_ms'] += int(obj.get('latency_ms') or 0)
            tot = int(obj.get('total_tokens') or 0)
            g['tokens'] += tot
            if not obj.get('ok') or obj.get('fallback_reason') or obj.get('provider_error_code'):
                g['wasted'] += tot
        elif ev == 'visual_task':
            g['status'] = obj.get('outcome') or g['status']
            g['duration_ms'] = int(obj.get('latency_ms') or 0)

with open(jsonl_out, 'w', encoding='utf-8') as out:
    for line in kept_lines[-(limit * 30):]:
        out.write(line + '\n')

selected = list(tasks.values())[-limit:]
md = [f"# ExperienceAI Server Inspector Report ({version})", ""]
txt = []
for g in selected:
    dot = '🟢' if g['status'] == 'completed' else ('🟡' if g['status'] == 'partially_completed' else '🔴')
    dur_s = f"{g['duration_ms']/1000:.2f}s" if g['duration_ms'] >= 1000 else f"{g['duration_ms']}ms"
    block = [
        f"{dot} Task {g['task_id'][:8]} ({g['status']})",
        f"   Duration       {dur_s} (net {g['net_ms']}ms | AI {g['ai_ms']}ms)",
        f"   AI calls       {g['ai_calls']}",
        f"   Tokens         {g['tokens']} (wasted {g['wasted']}) | Repeated: {g['repeated']}",
        ""
    ]
    for ok, op, dur, net, rep in g['steps']:
        mk = '✓' if ok else '✗'
        flag = ' [REPEATED]' if rep else ''
        net_s = f" (net {net}ms)" if net > 0 else ""
        block.append(f"   {mk} {op:<22} {dur:5}ms{net_s}{flag}")
    md.extend([f"## {dot} Task `{g['task_id'][:8]}`", "", "```text", *block, "```", ""])
    txt.extend([*block, "-" * 60])

with open(md_out, 'w', encoding='utf-8') as f:
    f.write('\n'.join(md) + '\n')
with open(txt_out, 'w', encoding='utf-8') as f:
    f.write('\n'.join(txt) + '\n')
print(f"Exported {len(selected)} tasks")
PYEOF
else
    tail -n "$((LIMIT * 30))" "$LOG_FILE" > "$JSONL_OUT"
    cp "$JSONL_OUT" "$TXT_OUT"
    printf "# ExperienceAI Server Log Snapshot (%s)\n\nRaw JSONL saved to %s\n" "$VERSION" "$JSONL_OUT" > "$MD_OUT"
fi

echo "=== Server Logs Saved ==="
echo "JSONL   : $JSONL_OUT"
echo "Markdown: $MD_OUT"
echo "Summary : $TXT_OUT"

#!/usr/bin/env bash
# Idempotent deployment: hpe-storage-smis-exporter x10 systemd instances.
#
# Usage (ON the exporter server, as root):
#   ./deploy.sh <config_dir> [binary_path]
#   config_dir  : directory containing the 10 <array>.yaml files
#                 (the cwd of the legacy nohup processes, e.g. find it via
#                  ls -l /proc/<PID>/cwd)
#   binary_path : defaults to the repo-built hpe-storage-smis-exporter
#
# Instance <-> port mapping (order matters, names are examples):
#   9101 array-01   9102 array-02   9103 array-03   9104 array-04   9105 array-05
#   9106 array-06   9107 array-07   9108 array-08   9109 array-09   9110 array-10
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"

# port order = array order (9101..9110)
ARRAYS=(
  array-01
  array-02
  array-03
  array-04
  array-05
  array-06
  array-07
  array-08
  array-09
  array-10
)

CONF_DIR="${1:?usage: ./deploy.sh <config_dir> [binary_path]}"
BIN_SRC="${2:-$SCRIPT_DIR/../../hpe-storage-smis-exporter}"
DEST=/opt/hpe-exporter

[ -x "$BIN_SRC" ] || { echo "binary not found/executable: $BIN_SRC"; exit 1; }

# 1. layout + files (config 600: contains SMI-S credentials)
mkdir -p "$DEST/bin" "$DEST/conf"
install -m 0755 "$BIN_SRC" "$DEST/bin/hpe-storage-smis-exporter"
for a in "${ARRAYS[@]}"; do
  [ -f "$CONF_DIR/$a.yaml" ] || { echo "missing config: $CONF_DIR/$a.yaml"; exit 1; }
  install -m 0600 "$CONF_DIR/$a.yaml" "$DEST/conf/$a.yaml"
done
install -m 0644 "$SCRIPT_DIR/hpe-exporter@.service" /etc/systemd/system/

# 2. stop legacy nohup processes (started manually on Jul08)
echo "-- stopping legacy processes ..."
pkill -f 'hpe-storage(-smis)?-exporter --config' || true
sleep 2
pkill -9 -f 'hpe-storage(-smis)?-exporter --config' 2>/dev/null || true

# 3. start all instances
systemctl daemon-reload
for a in "${ARRAYS[@]}"; do
  systemctl enable --now "hpe-exporter@$a"
done

# 4. verify: service active + /metrics reachable
echo "-- verification ..."
fail=0
for i in "${!ARRAYS[@]}"; do
  a=${ARRAYS[$i]}; port=$((9101 + i))
  if systemctl is-active --quiet "hpe-exporter@$a" \
     && curl -sf "http://localhost:$port/metrics" | grep -q '^hpe_up'; then
    printf 'OK   %-24s :%d\n' "$a" "$port"
  else
    printf 'FAIL %-24s :%d\n' "$a" "$port"
    fail=1
  fi
done

[ "$fail" -eq 0 ] && echo "-- all 10 instances deployed" \
                  || echo "-- some instances failed, check: journalctl -u 'hpe-exporter@*'"
exit $fail

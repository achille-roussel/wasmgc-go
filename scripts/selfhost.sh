#!/usr/bin/env bash
# Stage 1 → Stage 2 (Node) fixed-point self-host check.
#
# Usage:
#   scripts/selfhost.sh              # full Stage 2 of ./cmd/wasmgc-go
#   scripts/selfhost.sh --quick      # stage1 compiles println only
#
# Requires Node 26+ with JSPI. Set WASMGC_JS if lib/wasmgc.js is not discoverable.
# Opt-in full fixed-point is also available via: WASMGCO_SELFHOST=1 go test ./cmd/wasmgc-go -run SelfHost
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
cd "$ROOT"

export PATH="${HOME}/.nvm/versions/node/v26.13.1/bin:${PATH:-}"
NODE="${NODE:-$(command -v node)}"
GOROOT="${GOROOT:-${HOME}/.cache/wasmgc-go/goroot-go1.27.4}"
OUT="${OUT:-/tmp/wasmgc-selfhost}"
# Stage 2 under Wasm needs a large JS heap (fmt alone peaks ~5–6 GiB RSS;
# full cmd/wasmgc-go needs ~20+ GiB). Default 2 GiB OOMs; override via NODE_OPTIONS.
export NODE_OPTIONS="${NODE_OPTIONS:---max-old-space-size=24576}"
QUICK=0
if [[ "${1:-}" == "--quick" ]]; then
  QUICK=1
fi

mkdir -p "$OUT"
export WASMGC_JS="${WASMGC_JS:-$ROOT/lib/wasmgc.js}"

echo "==> building native driver"
go build -o "$OUT/wasmgc-go" ./cmd/wasmgc-go

if [[ ! -d "$GOROOT/src/runtime" ]]; then
  echo "==> materializing GOROOT"
  "$OUT/wasmgc-go" std materialize
  GOROOT="${HOME}/.cache/wasmgc-go/goroot-go1.27.4"
fi

# Same flags for Stage 1 and Stage 2 so the fixed-point compares equal paths.
FLAGS=(-pure -goroot "$GOROOT" -moduleroot "$ROOT" -opt=none -names=false)

echo "==> Stage 1: native compile ./cmd/wasmgc-go → stage1.wasm"
t0=$(date +%s)
"$OUT/wasmgc-go" build "${FLAGS[@]}" -target=node -o "$OUT/stage1.wasm" ./cmd/wasmgc-go
t1=$(date +%s)
STAGE1_SIZE=$(wc -c < "$OUT/stage1.wasm")
STAGE1_SHA=$(sha256sum "$OUT/stage1.wasm" | awk '{print $1}')
echo "    size=$STAGE1_SIZE sha256=$STAGE1_SHA time=$((t1 - t0))s"

run_stage1() {
  "$NODE" --experimental-wasm-growable-stacks --stack-size=65536 \
    "$OUT/stage1.wasm.js" "$@"
}

if [[ "$QUICK" -eq 1 ]]; then
  echo "==> Quick: stage1 compiles println"
  TMP=$(mktemp -d)
  cp -a cmd/wasmgc-go/testdata/println/. "$TMP/"
  (
    cd "$TMP"
    run_stage1 build "${FLAGS[@]}" -o "$OUT/hello-stage1.wasm" .
  )
  echo "==> running hello-stage1.wasm"
  "$NODE" --experimental-wasm-growable-stacks --stack-size=65536 \
    "$ROOT/lib/wasmgc.js" "$OUT/hello-stage1.wasm"
  echo "QUICK OK"
  exit 0
fi

echo "==> Stage 2 (Node): stage1.wasm compiles ./cmd/wasmgc-go → stage2-node.wasm"
t2=$(date +%s)
run_stage1 build "${FLAGS[@]}" -o "$OUT/stage2-node.wasm" ./cmd/wasmgc-go
t3=$(date +%s)
STAGE2_SIZE=$(wc -c < "$OUT/stage2-node.wasm")
STAGE2_SHA=$(sha256sum "$OUT/stage2-node.wasm" | awk '{print $1}')
echo "    size=$STAGE2_SIZE sha256=$STAGE2_SHA time=$((t3 - t2))s"

if [[ "$STAGE1_SHA" != "$STAGE2_SHA" ]]; then
  echo "FAIL: Stage 1 / Stage 2 SHA-256 mismatch"
  echo "  stage1:      $STAGE1_SHA ($STAGE1_SIZE bytes)"
  echo "  stage2-node: $STAGE2_SHA ($STAGE2_SIZE bytes)"
  exit 1
fi

echo "FIXED-POINT OK: SHA-256($STAGE1_SHA) size=$STAGE1_SIZE"
echo "  Stage1 compile: $((t1 - t0))s"
echo "  Stage2 compile: $((t3 - t2))s"

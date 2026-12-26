#!/usr/bin/env bash
# Stage 1 → Stage 2 (Node and headless Chrome) fixed-point self-host check.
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

echo "==> Stage 1 browser: native compile ./cmd/wasmgc-go → stage1-browser.wasm"
tb0=$(date +%s)
"$OUT/wasmgc-go" build "${FLAGS[@]}" -target=browser -o "$OUT/stage1-browser.wasm" ./cmd/wasmgc-go
tb1=$(date +%s)
STAGE1B_SIZE=$(wc -c < "$OUT/stage1-browser.wasm")
STAGE1B_SHA=$(sha256sum "$OUT/stage1-browser.wasm" | awk '{print $1}')
echo "    size=$STAGE1B_SIZE sha256=$STAGE1B_SHA time=$((tb1 - tb0))s"
if [[ "$STAGE1_SHA" != "$STAGE1B_SHA" ]]; then
  echo "FAIL: Stage 1 node / browser Wasm SHA-256 mismatch"
  echo "  stage1:         $STAGE1_SHA ($STAGE1_SIZE bytes)"
  echo "  stage1-browser: $STAGE1B_SHA ($STAGE1B_SIZE bytes)"
  exit 1
fi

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
  echo "FAIL: Stage 1 / Stage 2 Node SHA-256 mismatch"
  echo "  stage1:      $STAGE1_SHA ($STAGE1_SIZE bytes)"
  echo "  stage2-node: $STAGE2_SHA ($STAGE2_SIZE bytes)"
  exit 1
fi

echo "==> Stage 2 (Browser): stage1-browser.wasm compiles ./cmd/wasmgc-go → stage2-browser.wasm"
t4=$(date +%s)
OUT="$OUT" WASMGC_GOROOT="$GOROOT" WASMGC_SELFHOST_BROWSER_STAGE2=1 \
  go test ./cmd/wasmgc-go -run TestSelfhostBrowserStage2 -count=1 -timeout 180m -v
t5=$(date +%s)
STAGE2B_SIZE=$(wc -c < "$OUT/stage2-browser.wasm")
STAGE2B_SHA=$(sha256sum "$OUT/stage2-browser.wasm" | awk '{print $1}')
echo "    size=$STAGE2B_SIZE sha256=$STAGE2B_SHA time=$((t5 - t4))s"

if [[ "$STAGE1_SHA" != "$STAGE2B_SHA" ]]; then
  echo "FAIL: Stage 1 / Stage 2 Browser SHA-256 mismatch"
  echo "  stage1:          $STAGE1_SHA ($STAGE1_SIZE bytes)"
  echo "  stage2-browser:  $STAGE2B_SHA ($STAGE2B_SIZE bytes)"
  exit 1
fi

echo "FIXED-POINT OK: SHA-256($STAGE1_SHA) size=$STAGE1_SIZE"
echo "  stage1:          $STAGE1_SHA ($STAGE1_SIZE bytes)"
echo "  stage1-browser:  $STAGE1B_SHA ($STAGE1B_SIZE bytes)"
echo "  stage2-node:     $STAGE2_SHA ($STAGE2_SIZE bytes)"
echo "  stage2-browser:  $STAGE2B_SHA ($STAGE2B_SIZE bytes)"
echo "  Stage1 compile: $((t1 - t0))s"
echo "  Stage1 browser compile: $((tb1 - tb0))s"
echo "  Stage2 Node compile: $((t3 - t2))s"
echo "  Stage2 Browser compile: $((t5 - t4))s"

#!/bin/zsh
# Builds a universal (Apple silicon + Intel) logiccontentmanager binary.
set -euo pipefail
cd "${0:A:h}"

GOOS=darwin GOARCH=arm64 CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o build/logiccontentmanager-arm64 .
GOOS=darwin GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o build/logiccontentmanager-amd64 .
/usr/bin/lipo -create -output build/logiccontentmanager build/logiccontentmanager-arm64 build/logiccontentmanager-amd64
rm build/logiccontentmanager-arm64 build/logiccontentmanager-amd64
echo "Built build/logiccontentmanager"

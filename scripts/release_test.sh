#!/usr/bin/env bash
# Exercise the release script against a local remote. Never upload or build images.
set -euo pipefail
cd "$(dirname "$0")/.."
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
mkdir -p "$tmp/src/scripts" "$tmp/bin"
cp scripts/release.sh "$tmp/src/scripts/"
cp mono-release.yaml "$tmp/src/"
go build -o "$tmp/bin/monorelease" ./cmd/monorelease
export PATH="$tmp/bin:$PATH" GIT_CONFIG_GLOBAL=/dev/null GITHUB_TOKEN="" CI_COMMIT_BRANCH=""
for tool in gh go make; do
  printf '#!/bin/sh\nexit %s\n' "$([[ "$tool" == gh ]] && echo 1 || echo 0)" > "$tmp/bin/$tool"
  chmod +x "$tmp/bin/$tool"
done
cd "$tmp/src"
cp "$tmp/bin/monorelease" .
printf '#!/bin/sh\nprintf "%%s\\n" "$@" > build-args\n' > scripts/build-release.sh
chmod +x scripts/build-release.sh
git init -qb main
git config user.name test
git config user.email test@example.org
git init --bare -q "$tmp/remote"
git remote add origin "$tmp/remote"
touch go.mod
git add .
git commit -qm 'feat: first'
git tag monorelease@1.2.3
git tag monorelease@2.0.0-beta.1
echo change > go.mod
git commit -qam 'fix: stable'
scripts/release.sh --yes --no-image
git rev-parse --verify refs/tags/monorelease@1.2.4
printf '%s\n' --version 1.2.4 --no-docker | diff -u - build-args

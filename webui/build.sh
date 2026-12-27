#!/usr/bin/env bash
# shellcheck shell=bash
set -e

cd "$(dirname -- "$0")/.." || exit

if [ "${1:-}" = "--ci" ]; then
  npm ci --include=optional
else
  npm install --workspaces --include=optional
fi
npm run build -w @nogon/app

rm -rf server/static/app
mkdir -p server/static
cp -r webui/app/build server/static/app

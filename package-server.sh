#!/bin/sh
set -eu
cd "$(dirname "$0")"
umask 077
mkdir -p data
out=$(mktemp data/huikan-server.XXXXXX)
export COPYFILE_DISABLE=1
sources=$(mktemp)
trap 'rm -f "$sources"' EXIT
find internal -type f -name '*.go' ! -name '*_test.go' -print0 > "$sources"
tar -czf "$out" --null -T "$sources" Dockerfile .dockerignore compose.yaml compose.ghcr.yaml compose.dev.yaml compose.flex.yaml mysql-init.sql compose.public.yaml Caddyfile huikan.env.example go.mod go.sum main.go internal/mysqlstore/mysql_*.sql internal/workbench/spy_vix_daily.csv internal/workbench/trade_review.py internal/workbench/web/*.html internal/workbench/web/*.css internal/workbench/web/*.js
mv "$out" "$out.tar.gz"
echo "$out.tar.gz"

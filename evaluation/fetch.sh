#!/usr/bin/env bash
# Clones each benchmark of datasets.txt into evaluation/.work at its pinned
# commit. Safe to re-run: an existing checkout is moved to the pinned commit.
set -euo pipefail
cd "$(dirname "$0")"
mkdir -p .work
grep -v '^#' datasets.txt | while read -r name url commit; do
  [ -n "$name" ] || continue
  dir=".work/$name"
  if [ ! -d "$dir/.git" ]; then
    git init -q "$dir"
    git -C "$dir" remote add origin "$url"
  fi
  if [ "$(git -C "$dir" rev-parse -q --verify HEAD 2>/dev/null || true)" != "$commit" ]; then
    echo "fetching $name at $commit"
    git -C "$dir" fetch -q --depth 1 origin "$commit"
    git -C "$dir" checkout -q --force FETCH_HEAD
    git -C "$dir" clean -qfdx
  fi
  echo "$name $(git -C "$dir" rev-parse HEAD)"
done

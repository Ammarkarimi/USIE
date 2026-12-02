#!/bin/sh
# Entry point of the GitHub Action (action.yml): maps its inputs to
# `usie scan` flags. Arguments: path, fail-on, SARIF file, offline.
set -e
path=${1:-.}
fail_on=${2:-critical}
sarif=${3:-usie.sarif}
offline=${4:-false}
set -- scan "$path" --format sarif --output "$sarif" --fail-on "$fail_on" --annotations
if [ "$offline" = "true" ]; then
  set -- "$@" --offline
fi
exec usie "$@"

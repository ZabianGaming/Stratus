#!/usr/bin/env bash
# Fails if any module linked into the agent is GPL-family or has an unrecognized license.
set -euo pipefail
cd "$(dirname "${BASH_SOURCE[0]}")/.."
fail=0
while read -r path ver dir; do
  [ -z "$dir" ] && continue
  lic=$(ls "$dir" | grep -iE '^(LICENSE|COPYING)' | head -1 || true)
  head=$(head -c 2000 "$dir/$lic" 2>/dev/null | tr -s '[:space:]' ' ')
  case "$head" in
    *"GNU AFFERO"*|*"GNU GENERAL PUBLIC"*|*"GNU LESSER"*) kind=GPL-family; fail=1 ;;
    *"MIT License"*|*"Permission is hereby granted, free of charge"*) kind=MIT ;;
    *"Apache License"*) kind=Apache-2.0 ;;
    *"ISC License"*|*"Permission to use, copy, modify, and/or distribute this software for any purpose"*) kind=ISC ;;
    *"Redistribution and use in source and binary forms"*) kind=BSD ;;
    *) kind=UNKNOWN; fail=1 ;;
  esac
  printf '%-40s %-12s %s
' "$path" "$ver" "$kind"
done < <(go list -deps -f '{{with .Module}}{{if not .Main}}{{.Path}} {{.Version}} {{.Dir}}{{end}}{{end}}' ./cmd/... | sort -u)
[ "$fail" = 0 ] || { echo "license check failed"; exit 1; }

#!/usr/bin/env bash
# PII scrub for evidence files. Writes scrubbed copies to an output directory.
# JSON files go through scrub-pii.jq (attribute-aware). Text files get the same
# value patterns replaced. Raw exports stay outside the repository.
# Usage: bash docs/evidencias/scripts/scrub-evidence.sh OUT_DIR FILE...
set -euo pipefail

OUT="${1:?enter the output directory}"
shift
[ "$#" -gt 0 ] || { echo "usage: scrub-evidence.sh OUT_DIR FILE..." >&2; exit 2; }
HERE="$(cd "$(dirname "$0")" && pwd)"
mkdir -p "$OUT"

scrub_text() {
  sed -E \
    -e 's/quote:v[0-9]+:[^" ,;}]+/[REMOVED]/g' \
    -e 's/partner-(slow|flaky|degrading)-[0-9A-Fa-f]{8,}/[QUOTE_ID_REMOVED]/g' \
    -e 's/(^|[^0-9A-Za-z])[0-9]{3}\.?[0-9]{3}\.?[0-9]{3}-?[0-9]{2}([^0-9A-Za-z]|$)/\1[REMOVED]\2/g' \
    -e 's/(^|[^0-9A-Za-z])[A-Z]{3}-?[0-9][A-Z0-9][0-9]{2}([^0-9A-Za-z]|$)/\1[REMOVED]\2/g' \
    -e 's/[A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+\.[A-Za-z]{2,}/[REMOVED]/g' \
    -e 's/LDG[0-9]{4}/[REMOVED]/g' \
    -e 's/TEST1234/[REMOVED]/g' \
    "$1"
}

dests=()
for f in "$@"; do
  [ -f "$f" ] || { echo "missing file: $f" >&2; exit 2; }
  dest="$OUT/$(basename "$f")"
  if jq -e . "$f" >/dev/null 2>&1; then
    jq -f "$HERE/scrub-pii.jq" "$f" > "$dest"
  else
    scrub_text "$f" > "$dest"
  fi
  dests+=("$dest")
  echo "scrubbed: $f -> $dest"
done

if bash "$HERE/check-pii.sh" "${dests[@]}"; then
  exit 0
fi
echo "PII check failed: review the scrubbed files before publishing" >&2
exit 1

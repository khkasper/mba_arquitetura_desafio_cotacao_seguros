#!/usr/bin/env bash
# Returns 0 only when no sensitive pattern is found.
set -euo pipefail
if [ "$#" -eq 0 ]; then echo "usage: bash check-pii.sh FILE..." >&2; exit 2; fi

# Strips technical IDs so that hexadecimal digits and timestamps do not match.
# The checks below still look for documents and license plates in the remaining values.
acha=0
for f in "$@"; do
  if [ ! -f "$f" ]; then echo "missing file: $f" >&2; exit 2; fi
  # The check scripts define the search patterns themselves, so they are not scanned.
  case "/$f" in
    */scripts/*) echo "skipped (check script): $f"; continue ;;
  esac
  work="$(mktemp)"
  # Also drops the 16 GiB memory size in bytes (hw.memsize=17179869184 and "16 GiB (17179869184 bytes)"):
  # a memory size, not a document. Any other 11-digit value in that position is still reported.
  sed -E 's/"(traceID|spanID)"[[:space:]]*:[[:space:]]*"[0-9a-fA-F]+"/"\1":"ID"/g; s/"(startTime|duration|timestamp)"[[:space:]]*:[[:space:]]*[0-9]+/"\1":0/g; s/hw\.memsize=17179869184([^0-9]|$)/hw.memsize=MEM\1/g; s/(16 GiB \()17179869184( bytes\))/\1MEM\2/g' "$f" > "$work"

  # Sensitive attribute names whose value was not masked.
  if jq -e '.. | objects | select(has("key") and has("value") and (.key|type=="string")) |
      select(.key|test("cpf|cnpj|plate|placa|document|quote[_ .-]?id|birth|driver|email|authorization|cookie|password|secret|token|cache[_ .-]?key";"i")) |
      select(.value != "[REMOVED]")' "$f" >/dev/null 2>&1; then
    echo "PII: sensitive attribute not masked in $f"
    acha=1
  fi

  # Values of the synthetic loadgen data (cmd/loadgen/request.go) and generic patterns.
  if grep -oEi 'LDG[0-9]{4}|1234567890[0-9]|TEST1234|quote:v[0-9]+:|partner-(slow|flaky|degrading)-[0-9a-f]{8,}' "$work" | sort -u | head -n 20 | grep .; then
    echo "PII: sensitive value in $f"
    acha=1
  fi
  # 00000000000 only counts when it is not part of a longer number or a decimal fraction.
  if grep -oE '(^|[^0-9.])00000000000([^0-9.]|$)' "$work" | sort -u | head -n 20 | grep .; then
    echo "PII: sensitive value in $f"
    acha=1
  fi
  if grep -oE '[0-9]{3}\.[0-9]{3}\.[0-9]{3}-[0-9]{2}|[A-Z]{3}-?[0-9][A-Z0-9][0-9]{2}' "$work" | sort -u | head -n 20 | grep .; then
    echo "PII: possible CPF or license plate in $f"
    acha=1
  fi
  if grep -oE '(^|[^0-9A-Za-z])[0-9]{11}([^0-9A-Za-z]|$)' "$work" | sort -u | head -n 20 | grep .; then
    echo "PII: possible 11-digit document in $f"
    acha=1
  fi
  # Email addresses. The domain must contain a dot, so image digests such as
  # "image@sha256:..." do not match.
  if grep -oEi '[A-Za-z0-9._%+-]+@[A-Za-z0-9-]+(\.[A-Za-z0-9-]+)*\.[A-Za-z]{2,}' "$work" | sort -u | head -n 20 | grep .; then
    echo "PII: email address in $f"
    acha=1
  fi
  rm -f "$work"
done

if [ "$acha" -eq 0 ]; then
  echo "OK: no sensitive data found by the check patterns"
else
  echo "DO NOT PUBLISH: review the files above"
fi
exit "$acha"

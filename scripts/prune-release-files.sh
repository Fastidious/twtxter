#!/bin/bash
# prune-release-files.sh [--dry-run] [keep]
#
# Deletes the files attached to every release of fastidious/twtxter but the
# newest `keep` (default 5, by creation date). The releases, their tags
# and their notes stay: only the downloads go. Kept forever, every
# release's archives fill the Git server.
#
# Needs GITEA_TOKEN with write access to the repository's releases, the
# same token goreleaser publishes with. --dry-run lists what would go.
set -euo pipefail

API="${GITEA_API:-https://git.mills.io/api/v1}"
REPO="${GITEA_REPO:-fastidious/twtxter}"
DRY=""
if [ "${1:-}" = "--dry-run" ]; then
  DRY=1
  shift
fi
KEEP="${1:-5}"
case "${KEEP}" in
'' | *[!0-9]*)
  echo "keep must be a number: ${KEEP}" >&2
  exit 1
  ;;
esac
if [ "${KEEP}" -lt 1 ]; then
  echo "keep at least one release's files" >&2
  exit 1
fi
: "${GITEA_TOKEN:?GITEA_TOKEN is not set}"

# The token goes to curl on its standard input, never on its command line.
auth() { printf 'Authorization: token %s\n' "${GITEA_TOKEN}"; }

LIST="$(mktemp)"
trap 'rm -f "${LIST}"' EXIT

# Every release, one line each: created_at, id, tag, then its assets as
# id:size pairs. Paged until a page comes back empty.
page=1
while :; do
  body="$(auth | curl -fsS -H @- \
    "${API}/repos/${REPO}/releases?limit=50&page=${page}")"
  rows="$(printf '%s' "${body}" | python3 -c '
import json, sys
for r in json.load(sys.stdin):
    assets = " ".join("%d:%d" % (a["id"], a["size"]) for a in r.get("assets") or [])
    print(r["created_at"], r["id"], r["tag_name"], assets)
')"
  [ -n "${rows}" ] || break
  printf '%s\n' "${rows}" >>"${LIST}"
  page=$((page + 1))
done

total="$(wc -l <"${LIST}" | tr -d ' ')"
if [ "${total}" -le "${KEEP}" ]; then
  echo "prune: ${total} releases, keeping the files of all of them"
  exit 0
fi

files=0
bytes=0
# Newest first; skip the newest KEEP.
while read -r _created id tag assets; do
  for a in ${assets}; do
    asset="${a%%:*}"
    size="${a##*:}"
    files=$((files + 1))
    bytes=$((bytes + size))
    if [ -n "${DRY}" ]; then
      continue
    fi
    auth | curl -fsS -X DELETE -H @- \
      "${API}/repos/${REPO}/releases/${id}/assets/${asset}" >/dev/null
  done
  if [ -n "${assets}" ]; then
    echo "prune: ${tag}: $(echo "${assets}" | wc -w | tr -d ' ') files"
  fi
done < <(sort -r "${LIST}" | tail -n +"$((KEEP + 1))")

if [ -n "${DRY}" ]; then
  echo "prune: would delete ${files} files, $((bytes / 1000000)) MB, from releases older than the newest ${KEEP} (dry run: nothing deleted)"
else
  echo "prune: deleted ${files} files, $((bytes / 1000000)) MB, from releases older than the newest ${KEEP}"
fi

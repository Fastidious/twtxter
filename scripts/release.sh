#!/bin/bash
# Cuts a release: tags the next version on main, pushes the tag, and has
# goreleaser publish the archives on git.mills.io (see .goreleaser.yml).
#
#   scripts/release.sh             the last tag's patch number plus one
#                                  (v0.1.0 when there is no tag yet)
#   scripts/release.sh v0.2.0      that version
#   scripts/release.sh --snapshot  the archives a release would have, in
#                                  dist/, signed and notarised, with
#                                  nothing tagged or published
#
# GITEA_TOKEN (scope write:repository) must be set. The release notes are
# docs/releases/<tag>.md when it exists, or the file NOTES names, else the
# commits since the last tag. GORELEASER is the command that runs
# goreleaser (the Makefile pins one).
#
# The macOS binaries are signed with a Developer ID and notarised by
# Apple, with the same signing files as wisp's releases. $SIGNING_DIR
# (~/.config/wisp-signing) holds notary.env, which
# sets MACOS_SIGN_P12 (the Developer ID .p12), MACOS_NOTARY_KEY (an App
# Store Connect API key's .p8), MACOS_NOTARY_KEY_ID and
# MACOS_NOTARY_ISSUER_ID; the .p12's password is in the login keychain,
# as the generic password wisp-developer-id-p12. UNSIGNED=1 releases
# without signing or notarising.
set -euo pipefail

GORELEASER=${GORELEASER:-goreleaser}
SIGNING=${SIGNING_DIR:-$HOME/.config/wisp-signing}
tag=${1:-}

fail() {
	echo "release: $*" >&2
	exit 1
}

# signing exports what .goreleaser.yml's notarize reads, having checked
# that the .p12 opens with the keychain's password.
signing() {
	[ -f "$SIGNING/notary.env" ] ||
		fail "no $SIGNING/notary.env to sign the macOS binaries with (UNSIGNED=1 releases without)"
	set -a
	# shellcheck source=/dev/null
	. "$SIGNING/notary.env"
	set +a
	for v in MACOS_SIGN_P12 MACOS_NOTARY_KEY MACOS_NOTARY_KEY_ID MACOS_NOTARY_ISSUER_ID; do
		[ -n "${!v:-}" ] || fail "$SIGNING/notary.env doesn't set $v"
	done
	[ -f "$MACOS_SIGN_P12" ] || fail "no $MACOS_SIGN_P12"
	[ -f "$MACOS_NOTARY_KEY" ] || fail "no $MACOS_NOTARY_KEY"
	MACOS_SIGN_PASSWORD=$(security find-generic-password -a "$USER" -s wisp-developer-id-p12 -w) ||
		fail "no wisp-developer-id-p12 password in the login keychain"
	export MACOS_SIGN_PASSWORD
	certs=$(openssl pkcs12 -in "$MACOS_SIGN_P12" -passin env:MACOS_SIGN_PASSWORD -nokeys 2>/dev/null) ||
		fail "$MACOS_SIGN_P12 doesn't open with the keychain's password"
	# quill, which signs for goreleaser, writes a designated requirement
	# nothing satisfies (certificate root[…] for the intermediate's mark)
	# unless the .p12's chain runs up to Apple Root CA.
	grep -q '^subject=.*CN=Apple Root CA$' <<<"$certs" ||
		fail "$MACOS_SIGN_P12 has no Apple Root CA; build it with the whole chain (see the README)"
	cert=$(openssl pkcs12 -in "$MACOS_SIGN_P12" -passin env:MACOS_SIGN_PASSWORD -nokeys -clcerts 2>/dev/null)
	# The certificate lasts a year.
	openssl x509 -noout -checkend $((30 * 86400)) <<<"$cert" >/dev/null ||
		echo "release: the Developer ID certificate runs out within 30 days ($(openssl x509 -noout -enddate <<<"$cert")); renew it" >&2
	echo "Signing and notarising the macOS binaries as $(openssl x509 -noout -subject -nameopt multiline <<<"$cert" | sed -n 's/^ *commonName *= //p')"
}

if [ "$tag" = --snapshot ]; then
	signing
	$GORELEASER release --snapshot --clean
	exit
fi

[ -n "${GITEA_TOKEN:-}" ] || fail "GITEA_TOKEN isn't set"
[ "$(git branch --show-current)" = main ] || fail "releases are cut from main"
[ -z "$(git status --porcelain)" ] || fail "the working tree has changes"
remote=$(git ls-remote origin refs/heads/main | cut -f1)
[ "$(git rev-parse HEAD)" = "$remote" ] || fail "main isn't what origin has; push or pull first"
[ -z "${NOTES:-}" ] || [ -f "$NOTES" ] || fail "no notes file $NOTES"

if [ -z "$tag" ]; then
	last=$(git describe --tags --abbrev=0 2>/dev/null || true)
	if [ -z "$last" ]; then
		tag=v0.1.0
	else
		IFS=. read -r major minor patch <<<"${last#v}"
		tag="v$major.$minor.$((patch + 1))"
	fi
fi
[[ $tag =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]] || fail "a version looks like v1.2.3, not $tag"
dev=$(sed -n 's/^const devVersion = "\(.*\)"$/\1/p' cmd/twtxter/main.go)
[ "v$dev" = "$tag" ] ||
	fail "cmd/twtxter/main.go's devVersion is \"$dev\"; set it to \"${tag#v}\" and commit that before releasing $tag"
! git rev-parse -q --verify "refs/tags/$tag" >/dev/null || fail "$tag exists already"
if [ -z "${NOTES:-}" ] && [ -f "docs/releases/$tag.md" ]; then
	NOTES="docs/releases/$tag.md"
fi
echo "Notes: ${NOTES:-the commits since the last tag}"

if [ -n "${UNSIGNED:-}" ]; then
	echo "Not signing or notarising the macOS binaries (UNSIGNED is set)"
else
	signing
fi

echo "Testing $(git rev-parse --short HEAD) before tagging it $tag ..."
go test ./...

echo "Releasing $tag ..."
git tag -a -m "Release $tag" "$tag"
git push origin "refs/tags/$tag"
# Word splitting is wanted: GORELEASER may be "go run …@version".
$GORELEASER release --clean ${NOTES:+--release-notes "$NOTES"}
# Every release's archives stay on the Git server until removed: drop the
# files of releases older than the newest five (tags and notes stay).
"$(dirname "$0")/prune-release-files.sh" 5 ||
	echo "release: pruning old release files failed; the release itself is published" >&2
echo "Released: https://git.mills.io/fastidious/twtxter/releases/tag/$tag"

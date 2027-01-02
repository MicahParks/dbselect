#!/usr/bin/env bash
# check-builds.sh <version> <release time> <file>...: refuse what is not the release's own build, before a release takes
# it. A binary of another commit, of changes never committed, or for another machine; one with the development's
# keys, which trusts a license or an update anyone can sign, or its site; a Windows installer whose signature is missing or does not
# match; a macOS app that is not notarized. A macOS build may be of a commit that differs in the revoked licenses alone.
set -euo pipefail
. "$(dirname "$0")/lib.sh"

[ $# -ge 3 ] || die "usage: $0 <version> <release time> <file>..."
version=$1 released=$2
shift 2
dist=$(realpath "$(dirname "$1")")
out=$(mktemp -d)
trap 'rm -rf "$out"' EXIT

# Each file's binary, or a bundle's manifest, to /out under the file's own name.
docker run --rm --network none --user "$user" -v "$dist:/dist:ro" -v "$out:/out" "$(check_image)" bash -euo pipefail -c '
resources=opt/dbSelect/resources
signature() {
    local said current calculated subject issuer
    said=$(osslsigncode verify -in "$1" 2>/dev/null || true)
    field() { sed -n "s/^[[:space:]]*$1[[:space:]]*: *//p" <<<"$said" | sed -n "1s/ *$//p"; }
    current=$(field "Current message digest") calculated=$(field "Calculated message digest")
    subject=$(field Subject) issuer=$(field Issuer)
    [ -n "$current" ] || { echo "$2 is not signed" >&2; return 1; }
    [ "$current" = "$calculated" ] || { echo "$2 was changed after it was signed" >&2; return 1; }
    [[ $subject == *"O=Hypoxia, LLC"* ]] || { echo "$2 is signed by $subject" >&2; return 1; }
    [ "$subject" != "$issuer" ] || echo "$2 is self-signed: Windows warns of it" >&2
}
notarized() {
    7z l -ba -slt "$1" | grep -E "^Path = (.*/)?dbSelect\.app/Contents/CodeResources$" >/dev/null || { echo "$2 is not notarized" >&2; return 1; }
}
for path in "$@"; do
    f=${path##*/}
    case $f in
        *.deb) dpkg-deb --fsys-tarfile "/dist/$f" | tar -xO "./$resources/dbselect" >"/out/$f" ;;
        *.rpm) rpm2cpio "/dist/$f" | cpio -i --quiet --to-stdout "./$resources/dbselect" >"/out/$f" ;;
        *.exe)
            signature "/dist/$f" "$f"
            7z e -so "/dist/$f" "\$PLUGINSDIR/app-*.7z" >/tmp/app.7z
            7z e -so /tmp/app.7z resources/dbselect.exe >"/out/$f"
            signature "/out/$f" "the binary in $f"
            ;;
        *.zip | *.dmg)
            notarized "/dist/$f" "$f"
            7z e -so -r "/dist/$f" "*dbSelect.app/Contents/Resources/dbselect" >"/out/$f"
            ;;
        *.mcpb) 7z e -so -tzip "/dist/$f" manifest.json >"/out/$f" ;;
        *) echo "$f is no build" >&2; exit 1 ;;
    esac
done
' sh "$@"

development=()
for name in license_public_key release_public_key site; do
    value=$(sed -n "s/^$name := \"\(.*\)\"\$/\1/p" "$root/justfile")
    [ -n "$value" ] || die "the justfile names no $name"
    development+=(-e "$value")
done

commit=
for path in "$@"; do
    f=${path##*/}
    if [[ $f == *.mcpb ]]; then
        [ "$(jq -r .version "$out/$f")" = "$version" ] || die "$f is of version $(jq -r .version "$out/$f")"
        continue
    fi
    built=$(go version -m "$out/$f")
    setting() { awk -F '\t' -v name="$1=" '$2 == "build" && index($3, name) == 1 { print substr($3, length(name) + 1) }' <<<"$built"; }
    case $f in *-win-*) os=windows ;; *-mac-*) os=darwin ;; *) os=linux ;; esac
    case $f in *arm64* | *aarch64*) arch=arm64 ;; *) arch=amd64 ;; esac
    [ "$(setting GOOS) $(setting GOARCH)" = "$os $arch" ] || die "$f holds a binary for $(setting GOOS) $(setting GOARCH)"
    ! grep -qaF "${development[@]}" "$out/$f" || die "$f is a development build: package it with the production keys and site"
    [ "$(setting vcs.modified)" = false ] || die "$f was built with changes that are not committed"
    if [ "$(setting vcs.time)" = "$released" ]; then
        commit=${commit:-$(setting vcs.revision)}
        [ "$(setting vcs.revision)" = "$commit" ] && continue
    elif [ $os = darwin ] && [ -n "$commit" ]; then
        differs=$(git -C "$root" diff --name-only "$(setting vcs.revision)" "$commit") || differs=unknown
        [ "$differs" != internal/license/revoked.txt ] || continue
    fi
    die "$f is of commit $(setting vcs.revision), made $(setting vcs.time), not the release's, made $released"
done

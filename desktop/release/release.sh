#!/usr/bin/env bash
# release.sh: add desktop/package.json's version to the release tree, RELEASES_DIR, from desktop/dist/ (after the
# packages and the macOS files from Codemagic), signed with REPO_SIGN_KEY; both from the environment or .env.
#   builds/<version>/  every file but the Linux packages, SHA256SUMS of every file of the version, release.json
#   apt/  pool/main/ the .debs, every version kept; dists/stable/ regenerated and signed, its indexes by their hashes
#       too, so a client between two releases finds the index its signed file names; dbselect.asc, .sources
#   rpm/  the .rpms, each signed, every version kept; repodata/ regenerated, repomd.xml signed; dbselect.asc, .repo
#   flatpak/  an OSTree repository: the Flatpak built from the .debs (desktop/flatpak/build.sh), a signed commit of
#       each version on app/app.dbselect.dbSelect/<arch>/stable, every version kept; the summary signed, with static
#       deltas; dbselect.flatpakrepo and dbselect.flatpakref
# Append-only: a file of the tree whose bytes would change is refused before anything is written. Only the
# repositories' metadata, dbselect.sources, dbselect.repo, and the .flatpakrepo and .flatpakref are replaced.
# The version's entry in CHANGELOG.md, dated its release's UTC day, comes first; the Flatpak's metainfo lists every
# entry's notes. check-builds.sh refuses a file that is not the release's own build.
# RELEASE_TESTING_WITHOUT_MAC=1, for testing only, leaves out missing macOS files and warns of such a build.
set -euo pipefail
umask 022
. "$(dirname "$0")/lib.sh"
load_env

url=https://dl.dbselect.app
[ -n "${RELEASES_DIR-}" ] || die "RELEASES_DIR is not set: name the release tree in .env"
[ -n "${REPO_SIGN_KEY-}" ] && [ -f "$REPO_SIGN_KEY" ] || die "REPO_SIGN_KEY names no file: name repo-key's secret key in .env"
linux=$desktop/linux
for f in dbselect.asc dbselect.sources dbselect.repo; do
    [ -f "$linux/$f" ] || die "desktop/linux/$f is missing (repo-key makes dbselect.asc)"
done
[ -d "$linux/icons" ] || die "desktop/linux/icons/ is missing: just package draws it"
v=$(jq -r .version "$desktop/package.json")
[[ $v =~ ^[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.]+)?$ ]] || die "desktop/package.json: $v is not a version"
dist=$(realpath "$desktop/dist")
key=$(realpath "$REPO_SIGN_KEY")
mkdir -p "$RELEASES_DIR"
rel=$(realpath "$RELEASES_DIR")
exec {lock}>"$rel/.lock"
flock --nonblock "$lock" || die "another release is writing $rel"
# What a run that was stopped left: its stage, and the old Flatpak repository it was putting the new one in place of.
rm -rf "$rel"/.release.*
if [ -d "$rel/.flatpak.old" ]; then
    if [ -d "$rel/flatpak" ]; then rm -rf "$rel/.flatpak.old"; else mv "$rel/.flatpak.old" "$rel/flatpak"; fi
fi
time=$(jq -r '.releaseTime // empty' "$rel/builds/$v/release.json" 2>/dev/null || true)
time=${time:-$(date -u -d "${RELEASED:?RELEASED, the release time of the build, is unset}" +%Y-%m-%dT%H:%M:%SZ)}
(cd "$root" && go run ./cmd/changelog check "$v" "${time:0:10}") || die "CHANGELOG.md: write $v's notes, dated its release's UTC day"

builds=()
for f in "dbSelect-$v-win-x64.exe" "dbSelect-$v-win-arm64.exe" "dbSelect-$v-mac-arm64.dmg" "dbSelect-$v-mac-x64.dmg" \
    "dbSelect-$v-mac-arm64.zip" "dbSelect-$v-mac-x64.zip" "dbSelect-$v.mcpb"; do
    if [ ! -f "$dist/$f" ] && [[ $f == *-mac-* ]] && [ "${RELEASE_TESTING_WITHOUT_MAC-}" = 1 ]; then
        echo "testing: $f left out" >&2
        continue
    fi
    builds+=("$f")
done
debs=("dbSelect-$v-linux-amd64.deb" "dbSelect-$v-linux-arm64.deb")
rpms=("dbSelect-$v-linux-x86_64.rpm" "dbSelect-$v-linux-aarch64.rpm")
missing=()
for f in "${builds[@]}" "${debs[@]}" "${rpms[@]}"; do
    [ -f "$dist/$f" ] || missing+=("$f")
done
[ ${#missing[@]} -eq 0 ] || die "missing from desktop/dist/ (the macOS files come from Codemagic): ${missing[*]}"

stage=$(mktemp -d "$rel/.release.XXXXXX")
trap 'rm -rf "$stage"' EXIT

echo "checking that the files are $v's own builds"
TMPDIR=$stage "$(dirname "$0")/check-builds.sh" "$v" "$time" "${debs[@]/#/$dist/}" "${rpms[@]/#/$dist/}" "${builds[@]/#/$dist/}" ||
    [ "${RELEASE_TESTING_WITHOUT_MAC-}" = 1 ] || exit 1

mounts=(-v "$dist:/dist:ro" -v "$key:/key/secret.asc:ro" -v "$linux:/linux:ro" -v "$stage:/stage")
run() {
    docker run --rm --network none --user "$user" -e GNUPGHOME=/tmp/gnupg -e HOME=/tmp "${mounts[@]}" "$@"
}
gpg_setup='
mkdir -m 700 /tmp/gnupg
gpg --batch --quiet --import /key/secret.asc 2>/dev/null
fpr=$(gpg --batch --with-colons --show-keys /linux/dbselect.asc | awk -F: "/^fpr/ { print \$10; exit }")
gpg --batch --with-colons --list-secret-keys "$fpr" >/dev/null 2>&1 ||
    { echo "REPO_SIGN_KEY is not the secret half of desktop/linux/dbselect.asc" >&2; exit 1; }
'

new_debs=()
for f in "${debs[@]}"; do
    [ -e "$rel/apt/pool/main/$f" ] || new_debs+=("$f")
done
echo "checking the key and the new .debs: ${new_debs[*]:-none}"
run "$(apt_image)" bash -euo pipefail -c "$gpg_setup"'
version=${1//-/\~}
shift
for f in "$@"; do
    case $f in *-amd64.deb) arch=amd64 ;; *) arch=arm64 ;; esac
    got=$(dpkg-deb -f "/dist/$f" Package Version Architecture | tr "\n" " ")
    [ "$got" = "Package: dbselect Version: $version Architecture: $arch " ] || { echo "$f is $got" >&2; exit 1; }
    out=$(mktemp -d)
    dpkg-deb --fsys-tarfile "/dist/$f" | tar -x -C "$out" ./opt/dbSelect/resources/dbselect.asc ./opt/dbSelect/resources/dbselect.sources 2>/dev/null ||
        { echo "$f carries no repository files: package it again" >&2; exit 1; }
    for g in dbselect.asc dbselect.sources; do
        cmp -s "$out/opt/dbSelect/resources/$g" "/linux/$g" || { echo "$f carries another $g than desktop/linux/" >&2; exit 1; }
    done
done
' sh "$v" "${new_debs[@]}"

echo "checking and signing the .rpms"
mounts+=(-v "$rel:/rel:ro")
run "$(rpm_image)" bash -euo pipefail -c "$gpg_setup"'
db=$(mktemp -d)
rpmkeys --dbpath "$db" --import /linux/dbselect.asc
signed() {
    rpmkeys --dbpath "$db" --checksig "$1" | grep -q "signatures OK$" || { echo "$1 is not signed by the key" >&2; exit 1; }
}
digests() {
    rpm -qp --nosignature --qf "%{SHA256HEADER} %{PAYLOADSHA256}" "$1"
}
version=${1//-/\~}
shift
for f in "$@"; do
    case $f in *-x86_64.rpm) arch=x86_64 ;; *) arch=aarch64 ;; esac
    if [ -e "/rel/rpm/$f" ]; then
        signed "/rel/rpm/$f"
        [ "$(digests "/rel/rpm/$f")" = "$(digests "/dist/$f")" ] ||
            { echo "rpm/$f exists with another package: a release never replaces a file" >&2; exit 1; }
        continue
    fi
    got=$(rpm -qp --nosignature --qf "%{NAME} %{VERSION} %{ARCH}" "/dist/$f")
    [ "$got" = "dbselect $version $arch" ] || { echo "$f is $got" >&2; exit 1; }
    rpm2cpio "/dist/$f" | cpio -i --quiet --to-stdout ./opt/dbSelect/resources/dbselect.repo | cmp -s - /linux/dbselect.repo ||
        { echo "$f carries another dbselect.repo than desktop/linux/" >&2; exit 1; }
    cp "/dist/$f" "/stage/$f"
    GPG_TTY=/dev/null rpmsign --define "_gpg_name $fpr" --define "_gpg_digest_algo sha256" --addsign "/stage/$f" >/dev/null
    signed "/stage/$f"
done
' sh "$v" "${rpms[@]}"

: >"$stage/SHA256SUMS"
: >"$stage/builds.jsonl"
places=()
describe() {
    local name=$1 bytes=$2 at=$3 os='' arch='' format sha
    case $name in
        *-win-x64.exe) os=windows arch=x64 format=nsis ;;
        *-win-arm64.exe) os=windows arch=arm64 format=nsis ;;
        *-mac-arm64.dmg) os=macos arch=arm64 format=dmg ;;
        *-mac-x64.dmg) os=macos arch=x64 format=dmg ;;
        *-mac-arm64.zip) os=macos arch=arm64 format=zip ;;
        *-mac-x64.zip) os=macos arch=x64 format=zip ;;
        *-linux-amd64.deb) os=linux arch=x64 format=deb ;;
        *-linux-arm64.deb) os=linux arch=arm64 format=deb ;;
        *-linux-x86_64.rpm) os=linux arch=x64 format=rpm ;;
        *-linux-aarch64.rpm) os=linux arch=arm64 format=rpm ;;
        *.mcpb) format=mcpb ;;
    esac
    sha=$(sha256sum "$bytes" | cut -d ' ' -f 1)
    echo "$sha  $name" >>"$stage/SHA256SUMS"
    jq -cn --arg name "$name" --arg os "$os" --arg arch "$arch" --arg format "$format" --arg url "$url/$at/$name" \
        --arg sha256 "$sha" --argjson size "$(stat -L -c %s "$bytes")" \
        '{name: $name} + (if $os == "" then {} else {os: $os, arch: $arch} end)
            + {format: $format, url: $url, sha256: $sha256, size: $size}' >>"$stage/builds.jsonl"
}
# Each place: the bytes, and the path in the tree they go to or already are.
place() {
    if [ -e "$2" ]; then
        cmp -s "$1" "$2" || die "${2#"$rel"/} exists with other bytes: a release never replaces a file"
    else
        places+=("$1" "$2")
    fi
}
for f in "${builds[@]}"; do
    describe "$f" "$dist/$f" "builds/$v"
    place "$dist/$f" "$rel/builds/$v/$f"
done
for f in "${debs[@]}"; do
    describe "$f" "$dist/$f" apt/pool/main
    place "$dist/$f" "$rel/apt/pool/main/$f"
done
for f in "${rpms[@]}"; do
    if [ -e "$stage/$f" ]; then
        describe "$f" "$stage/$f" rpm
        places+=("$stage/$f" "$rel/rpm/$f")
    else
        describe "$f" "$rel/rpm/$f" rpm
    fi
done
jq -s --arg version "$v" --arg time "$time" '{version: $version, releaseTime: $time, builds: .}' \
    "$stage/builds.jsonl" >"$stage/release.json"
place "$stage/SHA256SUMS" "$rel/builds/$v/SHA256SUMS"
place "$stage/release.json" "$rel/builds/$v/release.json"
place "$linux/dbselect.asc" "$rel/apt/dbselect.asc"
place "$linux/dbselect.asc" "$rel/rpm/dbselect.asc"

# The Flatpak is built into a copy of flatpak/ whose files are links to the tree's, so an existing file that is
# replaced or removed is seen and refused, and the tree is not touched until the copy takes its place. flatpak drops
# the static deltas to a commit two versions back, which no summary names again and upload-release leaves on va1.
fsrc=$stage/flatpak-src
cp -r "$desktop/flatpak" "$fsrc"
cp -r "$linux/icons" "$fsrc/icons"
(cd "$root" && go run ./cmd/changelog appstream) >"$stage/releases.xml"
sed -i -e "/{{releases}}/{r $stage/releases.xml" -e 'd' -e '}' "$fsrc/app.dbselect.dbSelect.metainfo.xml"
cp "$dist/dbSelect-$v-linux-amd64.deb" "$fsrc/dbselect-x86_64.deb"
cp "$dist/dbSelect-$v-linux-arm64.deb" "$fsrc/dbselect-aarch64.deb"
mkdir "$stage/flatpak"
[ ! -d "$rel/flatpak" ] || cp -al "$rel/flatpak/." "$stage/flatpak/"
manifest=/stage/flatpak-src/app.dbselect.dbSelect.yml
mounts=(-v "$stage:/stage")
arches=$(run "$(flatpak_image)" bash /stage/flatpak-src/build.sh pending "$manifest" /stage/flatpak "$v" x86_64 aarch64)
if [ -n "$arches" ]; then
    echo "updating the Flatpak's runtime, SDK, and base from Flathub"
    docker run --rm -v "$flatpak_volume:/var/lib/flatpak" -v "$fsrc:/stage/flatpak-src:ro" "$(flatpak_image)" \
        bash /stage/flatpak-src/build.sh deps "$manifest" $arches
    echo "building the Flatpak for" $arches
    mounts=(-v "$key:/key/secret.asc:ro" -v "$linux:/linux:ro" -v "$stage:/stage" -v "$flatpak_volume:/var/lib/flatpak:ro")
    run "$(flatpak_image)" bash -euo pipefail -c "$gpg_setup"'
bash /stage/flatpak-src/build.sh build "$1" /stage/flatpak "$2" "$3" "$fpr" "${@:4}"
' sh "$manifest" "$v" "$time" $arches
    if [ -d "$rel/flatpak" ]; then
        while IFS= read -r -d '' f; do
            case $f in .lock | config | summary* | refs/* | summaries/* | delta-indexes/* | tmp/* | state/* | *.flatpakrepo | *.flatpakref) continue ;; esac
            if [ ! -e "$stage/flatpak/$f" ]; then
                [[ $f == deltas/* ]] || die "the Flatpak's build removed flatpak/$f: a release never removes a file"
            elif ! [ "$rel/flatpak/$f" -ef "$stage/flatpak/$f" ] && ! cmp -s "$rel/flatpak/$f" "$stage/flatpak/$f"; then
                die "the Flatpak's build changed flatpak/$f: a release never replaces a file"
            fi
        done < <(cd "$rel/flatpak" && find . -type f -printf '%P\0')
    fi
fi
gpg_key=$(awk '/^-----BEGIN/ { armor = 1; next } armor && /^$/ { body = 1; next } /^(=|-----END)/ { exit } body { printf "%s", $0 }' "$linux/dbselect.asc")
for f in dbselect.flatpakrepo dbselect.flatpakref; do
    sed "s|{{gpgKey}}|$gpg_key|" "$desktop/flatpak/$f" >"$stage/$f"
done

# Until the last signature is made the tree is half a release, which upload-release refuses.
: >"$rel/.unfinished"
for ((i = 0; i < ${#places[@]}; i += 2)); do
    src=${places[i]} dest=${places[i + 1]}
    mkdir -p "$(dirname "$dest")"
    if [[ $src != "$stage"/* ]]; then
        cp "$src" "$stage/.copy"
        chmod 644 "$stage/.copy"
        src=$stage/.copy
    fi
    mv "$src" "$dest"
    echo "added ${dest#"$rel"/}"
done
install -m 644 "$linux/dbselect.sources" "$rel/apt/dbselect.sources"
install -m 644 "$linux/dbselect.repo" "$rel/rpm/dbselect.repo"
if [ -n "$arches" ]; then
    [ ! -d "$rel/flatpak" ] || mv "$rel/flatpak" "$rel/.flatpak.old"
    mv "$stage/flatpak" "$rel/flatpak"
    rm -rf "$rel/.flatpak.old"
    echo "added the Flatpak's $v for" $arches
fi
for f in dbselect.flatpakrepo dbselect.flatpakref; do
    cmp -s "$stage/$f" "$rel/flatpak/$f" || install -m 644 "$stage/$f" "$rel/flatpak/$f"
done

echo "signing the apt repository"
mounts=(-v "$key:/key/secret.asc:ro" -v "$linux:/linux:ro" -v "$rel/apt:/apt")
run -w /apt "$(apt_image)" bash -euo pipefail -c "$gpg_setup"'
rm -rf dists.new
apt-ftparchive packages pool/main >/tmp/Packages
for arch in amd64 arm64; do
    mkdir -p dists.new/stable/main/binary-$arch
    awk -v arch=$arch -f /dev/stdin /tmp/Packages >dists.new/stable/main/binary-$arch/Packages <<"AWK"
BEGIN { RS = ""; ORS = "\n\n" }
$0 ~ "(^|\n)Architecture: (" arch "|all)(\n|$)"
AWK
    gzip -9nk dists.new/stable/main/binary-$arch/Packages
done
o=APT::FTPArchive::Release
apt-ftparchive -o $o::Origin=dbSelect -o $o::Label=dbSelect -o $o::Suite=stable -o $o::Codename=stable \
    -o "$o::Architectures=amd64 arm64" -o $o::Components=main -o $o::Acquire-By-Hash=yes -o "$o::Description=dbSelect, a database client" \
    release dists.new/stable >dists.new/Release
mv dists.new/Release dists.new/stable/Release
for index in dists.new/stable/main/binary-*/Packages*; do
    for sum in SHA256 SHA512; do
        mkdir -p "${index%/*}/by-hash/$sum"
        cp "$index" "${index%/*}/by-hash/$sum/$(${sum,,}sum "$index" | cut -d " " -f 1)"
    done
done
cd dists.new/stable
gpg --batch --local-user "$fpr" --digest-algo SHA512 --clearsign -o InRelease Release
gpg --batch --local-user "$fpr" --digest-algo SHA512 --armor --detach-sign -o Release.gpg Release
sqv --keyring /linux/dbselect.asc --cleartext --output /tmp/InRelease.text InRelease >/dev/null
sqv --keyring /linux/dbselect.asc --signature-file Release.gpg Release >/dev/null
cd /apt
rm -rf dists.old
[ ! -d dists ] || mv dists dists.old
mv dists.new dists
rm -rf dists.old
'

echo "signing the dnf repository"
mounts=(-v "$key:/key/secret.asc:ro" -v "$linux:/linux:ro" -v "$rel/rpm:/rpm")
run "$(rpm_image)" bash -euo pipefail -c "$gpg_setup"'
createrepo_c --quiet --update --general-compress-type gz /rpm
gpg --batch --yes --local-user "$fpr" --digest-algo SHA512 --armor --detach-sign -o /rpm/repodata/repomd.xml.asc /rpm/repodata/repomd.xml
gpg --batch --quiet --verify /rpm/repodata/repomd.xml.asc /rpm/repodata/repomd.xml 2>/dev/null
'
rm "$rel/.unfinished"
echo "released $v into $rel"

#!/usr/bin/env bash
# upload-release.sh: mirror the release tree, RELEASES_DIR (from the environment or .env), to va1's
# ~/dbselect.app/releases/, which Caddy serves as dl.dbselect.app. First the builds, the packages, the keys, the
# hashed repodata, and the Flatpak's objects and deltas, new files only, never one replaced; then the apt indexes and
# the Flatpak's summaries and delta indexes; then the signed files, the refs, and the .sources, .repo, .flatpakrepo, and
# .flatpakref, together, so a client never reads an index that names a file not there yet. Nothing on va1 is deleted.
set -euo pipefail
. "$(dirname "$0")/lib.sh"
load_env

[ -n "${RELEASES_DIR-}" ] && [ -d "$RELEASES_DIR" ] || die "RELEASES_DIR names no directory: name the release tree in .env"
src=$(realpath "$RELEASES_DIR")
dest=va1:dbselect.app/releases/
for f in apt/dists/stable/InRelease rpm/repodata/repomd.xml.asc flatpak/summary.sig; do
    [ -f "$src/$f" ] || die "$src/$f is missing: run release first"
done
exec {lock}>>"$src/.lock"
flock --shared --nonblock "$lock" || die "a release is writing $src"
[ ! -e "$src/.unfinished" ] || die "the last release into $src did not finish: run release again"
rsync=(rsync --recursive --links --times '--chmod=D755,F644' --exclude='.*' --itemize-changes)

"${rsync[@]}" --ignore-existing --exclude='/apt/dists*/' --exclude=/apt/dbselect.sources --exclude=/rpm/dbselect.repo \
    --exclude='/rpm/repodata/repomd.xml*' --exclude=/flatpak/ "$src/" "$dest"
"${rsync[@]}" --relative --ignore-existing "$src/./flatpak/objects/" "$src/./flatpak/deltas/" "$dest"
"${rsync[@]}" --relative --delay-updates "$src/./apt/dists/stable/main/" "$src/./flatpak/summaries/" \
    "$src/./flatpak/delta-indexes/" "$dest"
"${rsync[@]}" --relative --delay-updates "$src/./apt/dists/stable/Release" "$src/./apt/dists/stable/Release.gpg" \
    "$src/./apt/dists/stable/InRelease" "$src/./rpm/repodata/repomd.xml" "$src/./rpm/repodata/repomd.xml.asc" \
    "$src/./apt/dbselect.sources" "$src/./rpm/dbselect.repo" "$src/./flatpak/refs/" "$src/./flatpak/config" \
    "$src/./flatpak/summary" "$src/./flatpak/summary.sig" "$src/./flatpak/summary.idx" "$src/./flatpak/summary.idx.sig" \
    "$src/./flatpak/dbselect.flatpakrepo" "$src/./flatpak/dbselect.flatpakref" "$dest"

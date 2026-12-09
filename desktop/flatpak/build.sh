#!/usr/bin/env bash
# build.sh: the Flatpak's build, run by release.sh in its flatpak image. It reads the manifest beside it as
# flatpak-builder would and runs its build commands with the image's own tools, the arch's build directory at /app,
# so the aarch64 build runs no aarch64 code. Its commits go to app/<id>/<arch>/stable.
#   deps <manifest> <arch>...                             the runtime, SDK, and base from Flathub, installed or updated
#   pending <manifest> <repo> <version> <arch>...         the arches whose branch lacks the version
#   build <manifest> <repo> <version> <time> <key> <arch>...  commit the version for each arch, signed by key, then
#                                                         sign the summary and make the static deltas
set -euo pipefail

die() {
    echo "$*" >&2
    exit 1
}

flathub=https://dl.flathub.org/repo/flathub.flatpakrepo
branch=stable

# The manifest as JSON, refused if it asks for anything this script does not do as flatpak-builder would.
manifest() {
    python3 -c 'import json, sys, yaml; json.dump(yaml.safe_load(open(sys.argv[1])), sys.stdout)' "$1" | jq -c '
        def only($allowed; $what): (keys - $allowed) as $extra
            | if $extra == [] then . else error("\($what): \($extra | join(", ")) is not supported") end;
        only(["id", "runtime", "runtime-version", "sdk", "base", "base-version", "command", "separate-locales",
            "build-options", "finish-args", "modules"]; "the manifest")
        | if .["separate-locales"] == false then . else error("the manifest: separate-locales must be false") end
        | if .["build-options"] == {"no-debuginfo": true} then . else error("the manifest: build-options must be no-debuginfo alone") end
        | .modules[] |= (only(["name", "buildsystem", "build-commands", "sources"]; "module \(.name)")
            | if .buildsystem == "simple" then . else error("module \(.name): buildsystem must be simple") end
            | .sources[] |= (only(["type", "path", "dest", "dest-filename", "only-arches"]; "a source")
                | if .type == "file" or .type == "dir" then . else error("a source: type \(.type) is not supported") end))'
}

field() {
    jq -r --arg key "$1" '.[$key]' <<<"$m"
}

subject() {
    echo "dbSelect $1"
}

deps() {
    m=$(manifest "$1")
    shift
    local runtime sdk base rv bv arch
    runtime=$(field runtime) sdk=$(field sdk) base=$(field base) rv=$(field runtime-version) bv=$(field base-version)
    FLATPAK_TRIGGERSDIR=$(mktemp -d)
    export FLATPAK_TRIGGERSDIR
    flatpak remote-add --system --if-not-exists flathub "$flathub"
    for arch in "$@"; do
        flatpak install --system --noninteractive --or-update --no-deps --no-related flathub \
            "runtime/$runtime/$arch/$rv" "runtime/$sdk/$arch/$rv" "app/$base/$arch/$bv"
    done
}

# Each version is one commit whose subject names it; an arch's branch takes a version newer than its head, once.
pending() {
    m=$(manifest "$1")
    local repo=$2 v=$3 id arch ref subjects head
    shift 3
    id=$(field id)
    for arch in "$@"; do
        ref=app/$id/$arch/$branch
        if [ ! -d "$repo" ] || ! ostree --repo="$repo" rev-parse "$ref" >/dev/null 2>&1; then
            echo "$arch"
            continue
        fi
        subjects=$(ostree --repo="$repo" log "$ref" | awk '/^commit / { getline; while ($0 != "") getline; getline; sub(/^ +/, ""); print }')
        grep -qxF "$(subject "$v")" <<<"$subjects" && continue
        head=$(head -n 1 <<<"$subjects")
        head=${head#"$(subject '')"}
        [ "$(rpm --eval "%{lua: print(rpm.vercmp('${v//-/\~}', '${head//-/\~}'))}")" = 1 ] ||
            die "$ref is at $head, which is not older than $v: a release never moves a branch back"
        echo "$arch"
    done
}

build() {
    m=$(manifest "$1")
    local src repo=$2 v=$3 time=$4 key=$5 id runtime sdk base rv bv arch dir n i name work cmd
    src=$(cd "$(dirname "$1")" && pwd)
    shift 5
    id=$(field id) runtime=$(field runtime) sdk=$(field sdk) base=$(field base) rv=$(field runtime-version) bv=$(field base-version)
    local finish=()
    mapfile -t finish < <(jq -r '.["finish-args"][]' <<<"$m")
    n=$(jq '.modules | length' <<<"$m")
    for arch in "$@"; do
        dir=/tmp/flatpak/$arch
        flatpak build-init --arch="$arch" --base="$base" --base-version="$bv" "$dir" "$id" "$sdk" "$runtime" "$rv"
        [ ! -e "$dir/files/manifest.json" ] || mv "$dir/files/manifest.json" "$dir/files/manifest-base-1.json"
        ln -sfn "$dir/files" /tmp/app
        for ((i = 0; i < n; i++)); do
            name=$(jq -r --argjson i "$i" '.modules[$i].name' <<<"$m")
            work=/tmp/flatpak/$arch-build/$name
            mkdir -p "$work"
            while IFS=$'\t' read -r type path dest file; do
                mkdir -p "$work/$dest"
                case $type in
                    file) cp -p "$src/$path" "$work/$dest/${file:-$(basename "$path")}" ;;
                    dir) cp -a "$src/$path/." "$work/$dest/" ;;
                esac
            done < <(jq -r --argjson i "$i" --arg arch "$arch" '.modules[$i].sources[]
                | select((.["only-arches"] // [$arch]) | index($arch))
                | [.type, .path, (.dest // "."), (.["dest-filename"] // "")] | @tsv' <<<"$m")
            echo "building $name for $arch"
            while IFS= read -r -d '' cmd; do
                (cd "$work" && FLATPAK_ID=$id FLATPAK_ARCH=$arch FLATPAK_DEST=/app /bin/sh -c "$cmd")
            done < <(jq --raw-output0 --argjson i "$i" '.modules[$i]["build-commands"][]' <<<"$m")
        done
        jq . <<<"$m" >"$dir/files/manifest.json"
        appstreamcli compose --prefix=/ --origin="$id" --result-root="$dir/files" \
            --data-dir="$dir/files/share/app-info/xmls" --icons-dir="$dir/files/share/app-info/icons/flatpak" \
            "--components=$id,$id.desktop" "$dir/files" >/dev/null 2> >(grep -v '^WARNING: Glycin running without sandbox' >&2)
        flatpak build-finish --command="$(field command)" "${finish[@]}" "$dir" >/dev/null
        flatpak build-export --arch="$arch" --disable-sandbox --no-update-summary --gpg-sign="$key" \
            --gpg-homedir="$GNUPGHOME" --subject="$(subject "$v")" --timestamp="$time" "$repo" "$dir" "$branch"
    done
    flatpak build-update-repo --gpg-sign="$key" --gpg-homedir="$GNUPGHOME" --generate-static-deltas \
        --title=dbSelect --default-branch="$branch" "$repo"
}

[ $# -ge 1 ] || die "usage: $0 deps|pending|build …"
"$@"

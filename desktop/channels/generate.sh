#!/usr/bin/env bash
# Fills the templates beside this script from one version's release.json: the Homebrew cask, the Scoop manifest, and
# the winget manifests, under out (homebrew/Casks/, scoop/, winget/manifests/h/Hypoxia/dbSelect/<version>/).
# RELEASE_TESTING_WITHOUT_MAC=1 leaves out the cask, for a test release without macOS builds, as release.sh does.
set -euo pipefail

if [ $# -ne 2 ]; then
    echo "usage: $0 <release.json> <out dir>" >&2
    exit 2
fi
release=$1
out=$2
nomac=${RELEASE_TESTING_WITHOUT_MAC-}
templates=$(cd "$(dirname "$0")" && pwd)

# Every value lands in Ruby, YAML, and JSON strings unescaped, so each is held to characters safe in all three. The
# cask builds its URL from the version and the arch, as Homebrew's audit wants, so the .dmg URLs must match it.
vars=$(jq -c --arg nomac "$nomac" '
    def check($what; $pattern): if type == "string" and test($pattern) then . else error("release.json: bad \($what): \(tojson)") end;
    def build($os; $arch; $format):
        [.builds[] | select(.os == $os and .arch == $arch and .format == $format)]
        | if length == 1 then .[0] else error("release.json: \(length) \($os) \($arch) \($format) builds, want 1") end
        | {url: (.url | check("url"; "^https://[A-Za-z0-9._~/%+-]+$")), sha256: (.sha256 | check("sha256"; "^[0-9a-f]{64}$"))};
    (.version | check("version"; "^[0-9]+\\.[0-9]+\\.[0-9]+(-[0-9A-Za-z.]+)?$")) as $version
    | def cask($arch):
        build("macos"; $arch; "dmg")
        | "https://dl.dbselect.app/builds/\($version)/dbSelect-\($version)-mac-\($arch).dmg" as $want
        | if .url == $want then .sha256 else error("release.json: the cask downloads \($want), not \(.url)") end;
    build("windows"; "x64"; "nsis") as $winX64
    | build("windows"; "arm64"; "nsis") as $winArm64
    | (if $nomac == "1" then {} else {macArm64Sha256: cask("arm64"), macX64Sha256: cask("x64")} end) + {
        version: $version,
        releaseDate: (.releaseTime | check("releaseTime"; "^[0-9]{4}-[0-9]{2}-[0-9]{2}T") | .[:10]),
        winX64Url: $winX64.url, winX64Sha256: $winX64.sha256, winX64Sha256Upper: ($winX64.sha256 | ascii_upcase),
        winArm64Url: $winArm64.url, winArm64Sha256: $winArm64.sha256, winArm64Sha256Upper: ($winArm64.sha256 | ascii_upcase)
    }' "$release")
version=$(jq -r .version <<<"$vars")

render() {
    mkdir -p "$(dirname "$2")"
    jq -Rsj --argjson vars "$vars" --arg template "$1" '
        reduce ($vars | to_entries[]) as $v (.; gsub("\\{\\{" + $v.key + "\\}\\}"; $v.value))
        | if test("\\{\\{") then error("unfilled placeholder in \($template)") else . end' "$templates/$1" >"$2"
}

rm -rf "$out/homebrew" "$out/scoop" "$out/winget"
[ "$nomac" = 1 ] || render homebrew/dbselect.rb "$out/homebrew/Casks/dbselect.rb"
render scoop/dbselect.json "$out/scoop/dbselect.json"
winget=$out/winget/manifests/h/Hypoxia/dbSelect/$version
for file in Hypoxia.dbSelect.yaml Hypoxia.dbSelect.installer.yaml Hypoxia.dbSelect.locale.en-US.yaml; do
    render "winget/$file" "$winget/$file"
done
if [ "$nomac" = 1 ]; then
    echo "$out: Scoop and winget for $version, no Homebrew cask (RELEASE_TESTING_WITHOUT_MAC)"
else
    echo "$out: Homebrew, Scoop, and winget for $version"
fi

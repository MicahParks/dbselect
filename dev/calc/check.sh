#!/usr/bin/env bash
# An export written by the app's own writer (`resultXlsx`, through grid/xlsx.test.ts), opened in LibreOffice Calc in a
# container of its own: each cell's type and value read back, its date columns sorted, and the file opened in Calc's
# window under Xvfb, where any window but the document's is a prompt.
# The sample, what Calc must read, and the screenshots go to the directory named, else a temporary one.
#
#   dev/calc/check.sh [dir]
set -euo pipefail
here=$(cd "$(dirname "$0")" && pwd)
out=${1:-$(mktemp -d)}
mkdir -p "$out"
out=$(cd "$out" && pwd)

docker build -q -t dbselect-calc - <"$here/Dockerfile" >/dev/null
cd "$here/../../frontend"
if ! DBSELECT_CALC_SAMPLE="$out" npx vitest run app/grid/xlsx.test.ts -t "LibreOffice Calc" >"$out/vitest.log" 2>&1; then
    cat "$out/vitest.log"
    exit 1
fi
cp "$here/check.py" "$out/"
echo "the sample and the screenshots: $out"
docker run --rm --network none --user "$(id -u):$(id -g)" -e HOME=/tmp -v "$out:/work" \
    dbselect-calc python3 -u /work/check.py /work

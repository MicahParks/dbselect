#!/usr/bin/env bash
# A table exported to be edited, opened, edited, and saved by LibreOffice Calc in a container of its own, and compared
# with its table: only what was edited is a difference.
set -euo pipefail
here=$(cd "$(dirname "$0")" && pwd)
docker build -q -t dbselect-calc - <"$here/Dockerfile" >/dev/null
cd "$here/../.."
DBSELECT_CALC_EDIT="$here/edit.py" go test ./internal/datacompare -count=1 -run TestEditedInCalc "$@"

#!/bin/sh
# Electron keeps its single-instance socket under TMPDIR: the app's directory under XDG_RUNTIME_DIR is one every
# instance of the app shares.
export TMPDIR="$XDG_RUNTIME_DIR/app/$FLATPAK_ID"
exec zypak-wrapper /app/dbSelect/dbselect-desktop "$@"

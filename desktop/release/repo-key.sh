#!/usr/bin/env bash
# repo-key.sh <dir>: make, once, the OpenPGP key that signs the apt and dnf repositories: RSA 4096, no passphrase,
# no expiry. The armored secret key goes to <dir>/dbselect-repo.key, outside the repository: name it in .env as
# REPO_SIGN_KEY and keep a copy where a lost machine does not take it. The armored public key goes to
# desktop/linux/dbselect.asc, which the packages and the repositories carry. Without the secret key no release can
# be signed for the installs that trust it, so it is never replaced.
set -euo pipefail
. "$(dirname "$0")/lib.sh"

[ $# -eq 1 ] || die "usage: $0 <dir>"
dir=$(realpath -m "$1")
case $dir/ in "$root"/*) die "$dir is inside the repository: make the key outside it" ;; esac
[ ! -e "$dir/dbselect-repo.key" ] || die "$dir/dbselect-repo.key exists: the key is made once"
[ ! -e "$desktop/linux/dbselect.asc" ] || die "desktop/linux/dbselect.asc exists: the key is made once"
mkdir -p "$dir"
chmod 700 "$dir"

docker run --rm --network none --user "$user" -v "$dir:/out" -v "$desktop/linux:/pub" "$(apt_image)" sh -euc '
    export GNUPGHOME="$(mktemp -d)"
    gpg --batch --quiet --pinentry-mode loopback --passphrase "" \
        --quick-gen-key "dbSelect <support@hypoxia.dev>" rsa4096 sign never
    fpr=$(gpg --batch --with-colons --list-secret-keys | awk -F: "/^fpr/ { print \$10; exit }")
    (umask 077 && gpg --batch --armor --pinentry-mode loopback --passphrase "" --export-secret-keys "$fpr" >/out/dbselect-repo.key)
    gpg --batch --armor --export-options export-minimal --export "$fpr" >/pub/dbselect.asc
    echo "$fpr"
' | {
    read -r fpr
    echo "made key $fpr"
    echo "public: desktop/linux/dbselect.asc (commit it)"
    echo "secret: in .env, REPO_SIGN_KEY=$dir/dbselect-repo.key"
}

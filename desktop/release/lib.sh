# Sourced by the release scripts: the paths, .env, and the images the tools run in.

root=$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)
desktop=$root/desktop
user="$(id -u):$(id -g)"

die() {
    echo "$*" >&2
    exit 1
}

# The root .env (git-ignored, mode 600), under any value the environment already sets.
load_env() {
    local key=${REPO_SIGN_KEY-} dir=${RELEASES_DIR-}
    if [ -f "$root/.env" ]; then
        set -a
        . "$root/.env"
        set +a
    fi
    REPO_SIGN_KEY=${key:-${REPO_SIGN_KEY-}}
    RELEASES_DIR=${dir:-${RELEASES_DIR-}}
}

# Debian's apt-ftparchive, gpg, and sqv, the verifier Debian's apt runs.
apt_image() {
    docker build -q -t localhost/dbselect-release-apt - >/dev/null <<'DOCKERFILE'
FROM debian:13
RUN apt-get update && apt-get install -y --no-install-recommends apt-utils gnupg sqv && rm -rf /var/lib/apt/lists/*
DOCKERFILE
    echo localhost/dbselect-release-apt
}

# What takes a package apart and reads its signature: 7-Zip for NSIS, .zip, and .dmg, and osslsigncode.
check_image() {
    docker build -q -t localhost/dbselect-release-check - >/dev/null <<'DOCKERFILE'
FROM debian:13
RUN apt-get update && apt-get install -y --no-install-recommends 7zip ca-certificates osslsigncode cpio rpm2cpio && rm -rf /var/lib/apt/lists/*
DOCKERFILE
    echo localhost/dbselect-release-check
}

# Fedora's createrepo_c, rpmsign, and gpg.
rpm_image() {
    docker build -q -t localhost/dbselect-release-rpm - >/dev/null <<'DOCKERFILE'
FROM fedora:45
RUN dnf -y install createrepo_c rpm-sign gnupg2 cpio diffutils && dnf clean all
DOCKERFILE
    echo localhost/dbselect-release-rpm
}

# Fedora's flatpak, ostree, and appstreamcli, for desktop/flatpak/build.sh, whose build commands reach each arch's
# build directory through /app, a link to /tmp/app. The runtime, SDK, and base it builds on are kept between runs in
# the volume flatpak_volume.
flatpak_image() {
    docker build -q -t localhost/dbselect-release-flatpak - >/dev/null <<'DOCKERFILE'
FROM fedora:45
RUN dnf -y install flatpak ostree appstream-compose bsdtar gnupg2 python3-pyyaml jq && dnf clean all && ln -s /tmp/app /app
DOCKERFILE
    echo localhost/dbselect-release-flatpak
}
flatpak_volume=dbselect-release-flatpak

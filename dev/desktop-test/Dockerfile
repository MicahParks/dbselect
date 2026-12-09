# A Linux desktop's secret stores with no desktop: GNOME Keyring, KWallet (Plasma 6's Secret Service), and pass on
# GnuPG, each on a session bus of its own and a virtual display, for dev/desktop-test/prove.sh. Built from stdin,
# with no context: docker build -t dbselect-desktop-test - < dev/desktop-test/Dockerfile
FROM ubuntu:26.04@sha256:d66b366dac61b575bee2aef07e9c26e8070096fbe84a3d4d3eb0da069b5d76db

RUN apt-get update \
 && DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends \
    curl dbus dbus-bin fonts-dejavu-core gcr gnome-keyring gnupg imagemagick kwallet6 pass pinentry-curses \
    pinentry-gnome3 pinentry-tty procps qt6-qpa-plugins x11-utils xdotool xvfb \
 && rm -rf /var/lib/apt/lists/*

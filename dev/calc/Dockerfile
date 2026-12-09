FROM ubuntu:26.04
RUN apt-get update \
  && DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends \
    fonts-crosextra-carlito fonts-dejavu-core imagemagick libreoffice-calc python3-uno xdotool xvfb \
  && rm -rf /var/lib/apt/lists/*

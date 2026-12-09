# syntax=docker/dockerfile:1
FROM electronuserland/builder:24-wine-10.26
RUN apt-get update \
    && apt-get install -y --no-install-recommends openjdk-25-jre-headless \
    && rm -rf /var/lib/apt/lists/*
ADD --checksum=sha256:6cf58aa080e7ff82656f320cff8d4a3bff30408df8766806dcba3740dd839fa5 --chmod=644 \
    https://github.com/ebourg/jsign/releases/download/7.6/jsign-7.6.jar /opt/jsign.jar

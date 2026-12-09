# sqlpackage, from Microsoft's official Linux zip, for dev/tools/sqlpackage: no SQL Server image carries it.
FROM debian:trixie-slim AS download
RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates curl unzip && rm -rf /var/lib/apt/lists/*
RUN curl -fsSL -o /tmp/sqlpackage.zip https://aka.ms/sqlpackage-linux && mkdir /opt/sqlpackage && unzip -q /tmp/sqlpackage.zip -d /opt/sqlpackage && chmod +x /opt/sqlpackage/sqlpackage

FROM debian:trixie-slim
RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates libicu76 && rm -rf /var/lib/apt/lists/*
COPY --from=download /opt/sqlpackage /opt/sqlpackage
ENV HOME=/tmp DOTNET_CLI_TELEMETRY_OPTOUT=1
ENTRYPOINT ["/opt/sqlpackage/sqlpackage"]

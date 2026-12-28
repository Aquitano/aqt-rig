FROM --platform=$BUILDPLATFORM oven/bun:1.4.5 AS bun
FROM --platform=$BUILDPLATFORM node:26.14.0-bookworm-slim AS build
COPY --from=bun /usr/local/bin/bun /usr/local/bin/bun
WORKDIR /src/hub
COPY package.json bun.lock ./
RUN bun install --frozen-lockfile --ignore-scripts
COPY . ./
RUN bun run build && mkdir /src/data

FROM build AS pilot-build
RUN bun build src/server/pilot.ts --target=node --format=esm --outfile=dist/pilot.mjs --minify

FROM rust:1.100.1-bookworm AS observer
WORKDIR /src
COPY observer/Cargo.toml observer/Cargo.lock observer/build.rs ./
COPY observer/src/ src/
RUN cargo build --release --locked && cp target/release/librig_hub.so /rig-hub.so

FROM observer AS proxy
ARG TARGETARCH
RUN case "$TARGETARCH" in \
      amd64) name=amd64; checksum=29bf9f8e78220c627e3bb04e7a9cded00daa0286e7cbdd6fb590abbd1d01ebb2 ;; \
      arm64) name=aarch64; checksum=69595e2bd2d9f96bf97ab0c62f6c17030df1ed39f249d7930212845561a8a2d8 ;; \
      *) exit 1 ;; esac && \
    curl -fsSL "https://github.com/router-for-me/CLIProxyAPI/releases/download/v8.1.23/CLIProxyAPI_8.1.23_linux_${name}.tar.gz" -o proxy.tar.gz && \
    echo "$checksum  proxy.tar.gz" | sha256sum -c - && \
    tar -xf proxy.tar.gz cli-proxy-api LICENSE

FROM node:26.14.0-bookworm-slim AS gateway
COPY --from=proxy /src/cli-proxy-api /src/LICENSE /opt/gateway/
COPY --from=proxy /rig-hub.so /opt/gateway/plugins/
COPY --from=proxy /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/
ENV HOME=/tmp
WORKDIR /tmp
USER node
ENTRYPOINT ["/opt/gateway/cli-proxy-api", "-config", "/etc/gateway/config.yaml", "-local-model"]

FROM node:26.14.0-bookworm-slim AS runtime
WORKDIR /app
COPY --from=build --chown=node:node /src/data ./data
COPY --from=build /src/hub/dist/index.html /src/hub/dist/server.mjs /src/hub/dist/rig-hub.cjs dist/
ENV NODE_ENV=production HUB_DATA=/app/data PORT=8787
USER node
EXPOSE 8787
HEALTHCHECK --interval=30s --timeout=3s --start-period=30s CMD ["node","-e","fetch('http://127.0.0.1:8787/healthz').then(r=>process.exit(r.ok?0:1))"]

FROM runtime AS pilot
COPY --from=proxy /src/cli-proxy-api /src/LICENSE /rig-hub.so /opt/pilot/
COPY --from=pilot-build /src/hub/dist/pilot.mjs dist/
CMD ["node", "dist/pilot.mjs"]

FROM runtime AS hub
CMD ["node", "dist/server.mjs"]

# Build from the repo root: docker build -f hub/Dockerfile -t aqt-rig-hub .
# The hub serves and runs the aqt-rig binary that HUB_BINARY names, so mount one at /data/aqt-rig.
# Changing rig.ts also needs mise and the Node that rig.yaml names, which this image does not carry.
FROM oven/bun:1.4.3
RUN apt-get update && apt-get install -y --no-install-recommends git ca-certificates && rm -rf /var/lib/apt/lists/*
WORKDIR /app
COPY internal/rigts/status.ts internal/rigts/status.ts
COPY hub/server.ts hub/server.ts
ENV HUB_HOST=0.0.0.0 HUB_PORT=8787 HUB_DATA=/data HUB_BINARY=/data/aqt-rig
VOLUME /data
EXPOSE 8787
CMD ["bun", "hub/server.ts"]

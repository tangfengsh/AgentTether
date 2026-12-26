FROM --platform=$BUILDPLATFORM node:24-alpine AS web
WORKDIR /frontend
ENV EXPO_NO_TELEMETRY=1
COPY frontend/package.json frontend/package-lock.json ./
RUN npm ci --no-audit --no-fund
COPY frontend ./
COPY harmony/entry/src/main/resources/rawfile/harmony-ota.js /harmony/entry/src/main/resources/rawfile/harmony-ota.js
RUN npm run build:web

FROM golang:1.26-alpine AS go-source
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd ./cmd
COPY internal ./internal

FROM go-source AS build
ARG AGENTTETHER_BUILD_VERSION
ARG AGENTTETHER_PRIMARY_RELEASE_PUBLIC_KEY
RUN CGO_ENABLED=0 go build -trimpath \
    -ldflags="-s -w -X agenttether/internal/protocol.PrimaryReleaseKey=${AGENTTETHER_PRIMARY_RELEASE_PUBLIC_KEY} ${AGENTTETHER_BUILD_VERSION:+-X agenttether/internal/protocol.ReleaseVersion=${AGENTTETHER_BUILD_VERSION}}" \
    -o /out/agenttether-hub ./cmd/agenttether-hub
RUN /out/agenttether-hub --version > /out/worker-version.txt

FROM go-source AS windows-worker
RUN apk add --no-cache zip && mkdir -p /worker-package /out
COPY scripts/Enable-Agent-Sessions.cmd /worker-package/Enable-Agent-Sessions.cmd
COPY --from=build /out/worker-version.txt /worker-package/worker-version.txt
ARG AGENTTETHER_WORKER_RELEASE_PUBLIC_KEY
ARG AGENTTETHER_BUILD_VERSION
RUN CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -trimpath \
    -ldflags="-s -w -X agenttether/internal/protocol.WorkerReleaseKey=${AGENTTETHER_WORKER_RELEASE_PUBLIC_KEY} ${AGENTTETHER_BUILD_VERSION:+-X agenttether/internal/protocol.ReleaseVersion=${AGENTTETHER_BUILD_VERSION}}" \
    -o /worker-package/agenttether-worker-windows-amd64.exe ./cmd/agenttether-worker
WORKDIR /worker-package
RUN zip -9 /out/AgentTether-Windows-x64.zip Enable-Agent-Sessions.cmd agenttether-worker-windows-amd64.exe worker-version.txt

FROM alpine:3.23
RUN apk add --no-cache ca-certificates \
    && mkdir /data /run/agenttether-mobile \
    && chown 65532:65532 /data /run/agenttether-mobile \
    && chmod 750 /run/agenttether-mobile
COPY --from=build /out/agenttether-hub /usr/local/bin/agenttether-hub
COPY --from=web /frontend/dist /usr/share/agenttether/web
COPY --from=windows-worker /out/AgentTether-Windows-x64.zip /usr/share/agenttether/installers/AgentTether-Windows-x64.zip
USER 65532:65532
ENV AGENTTETHER_DB=/data/agenttether.db AGENTTETHER_LISTEN=0.0.0.0:8080 AGENTTETHER_WEB_DIR=/usr/share/agenttether/web
ENV AGENTTETHER_WINDOWS_WORKER_ZIP=/usr/share/agenttether/installers/AgentTether-Windows-x64.zip
EXPOSE 8080
ENTRYPOINT ["agenttether-hub"]

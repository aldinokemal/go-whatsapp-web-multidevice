# For release rehearsal, supply only signed release files via
# --build-context voip-assets=/path/to/assets. Otherwise use the public pin.
FROM scratch AS voip-assets

############################
# STEP 1 build executable binary
############################
FROM --platform=$BUILDPLATFORM tonistiigi/xx:1.10.0@sha256:40fe21f44bb8cddf1eb1226db190d0a984118f62ee02a91b77d99448d28264a6 AS xx

# Compile on the build machine for the target platform: Go under QEMU took 9-16 minutes for armv7.
FROM --platform=$BUILDPLATFORM golang:1.27.5-alpine3.25@sha256:116c17d8c68fa18fe4d06e6701246279c4640780f2b45d91282fa33b3bc8e3b1 AS builder
COPY --from=xx / /
RUN apk add --no-cache clang lld
WORKDIR /whatsapp

# Cache dependencies — only re-downloads when go.mod/go.sum change
COPY ./src/go.mod ./src/go.sum ./
RUN go mod download

# Copy source and build
COPY ./src .
ARG TARGETPLATFORM
RUN xx-apk add --no-cache gcc musl-dev
# Clang assumes NEON on ARMv7 and Alpine's GCC does not. Some ARMv7 boards lack it.
RUN if [ "$(xx-info arch)" = arm ]; then export CGO_CFLAGS="-O2 -g -mfpu=vfpv3-d16"; fi && \
    CGO_ENABLED=1 xx-go build -trimpath -ldflags="-w -s" -o /app/whatsapp && xx-verify /app/whatsapp
RUN CGO_ENABLED=0 xx-go build -trimpath -o /app/bundle ./infrastructure/voip/cmd/bundle && xx-verify /app/bundle

# The bundler picks the worker for its own architecture and runs it, so it needs the target platform.
FROM alpine:3.25.0@sha256:69447917796609cfd4bc55d0e4989e311549510ca3c5ee4eb768e25dce5f78bc AS bundle
RUN apk add --no-cache gcompat
COPY --from=builder /app/bundle /usr/local/bin/bundle
RUN --mount=type=bind,from=voip-assets,target=/assets \
    source_dir="" && \
    if [ -n "$(ls -A /assets)" ]; then source_dir=/assets; fi && \
    bundle "$source_dir" /bundle && \
    chmod 0444 /bundle/* && chmod 0555 /bundle/worker

#############################
## STEP 2 build a smaller image
#############################
# Use the multi-platform index so a cached single-platform tag cannot
# supply a different architecture than the worker and server.
FROM alpine:3.25.0@sha256:69447917796609cfd4bc55d0e4989e311549510ca3c5ee4eb768e25dce5f78bc
RUN apk add --no-cache ffmpeg libwebp-tools poppler-utils tzdata su-exec

# BusyBox adduser rejects uid == gid when that gid already exists as a group; use distinct ids.
# Host bind mounts (if entrypoint cannot chown): chown -R 20001:20000 storages statics
ARG APP_UID=20001
ARG APP_GID=20000
RUN addgroup -g "${APP_GID}" gowa && \
	adduser -D -u "${APP_UID}" -G gowa -h /app gowauser

ENV TZ=UTC
WORKDIR /app

# Copy compiled from builder.
COPY --from=builder /app/whatsapp /app/whatsapp
COPY --from=bundle /bundle/ /opt/gowa-voip/
COPY docker/entrypoint.sh /entrypoint.sh
RUN ln -s /app/whatsapp /usr/local/bin/gowa && \
	chmod +x /entrypoint.sh && chown -R gowauser:gowa /app

# Root only for entrypoint (ownership fix on volumes); process becomes gowauser.
USER root
ENTRYPOINT ["/entrypoint.sh"]
CMD [ "rest" ]

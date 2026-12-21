# syntax=docker/dockerfile:1
# Build stage — toolchain image must satisfy the go.mod directive;
# keep both in sync when bumping either.
FROM golang:1.27.5-alpine@sha256:8a75a689dd0c842764e6df05ff6d8a06fd2c2824f3668352f747bef28e6b39fa AS builder

WORKDIR /build

COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download

# Narrow copy: only the trees the binary needs (cmd, internal). The rest of
# the repository stays out of the build context — see .dockerignore.
COPY cmd/ cmd/
COPY internal/ internal/
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 go build -o /build/lena ./cmd/lena

# Created in the builder so the distroless stage can copy the directory
# (it has no mkdir); the import inbox is shared with the host for recipe
# OCR uploads.
RUN mkdir -p /data/import/inbox /data/import/work

# Debug stage — alpine with a shell and curl so `docker exec` works while
# testing. Selected explicitly via `target: debug` in
# docker-compose.debug.yml; never ship this target. It intentionally sits
# before the production runtime so an untargeted build cannot accidentally
# produce the debug image.
FROM alpine:3.25@sha256:69447917796609cfd4bc55d0e4989e311549510ca3c5ee4eb768e25dce5f78bc AS debug

RUN apk add --no-cache ca-certificates curl

WORKDIR /app

COPY --from=builder /build/lena /app/lena
RUN mkdir -p /data/import/inbox /data/import/work && chown -R 65534:65534 /data/import

EXPOSE 8080

USER nobody

ENTRYPOINT ["/app/lena"]

# Runtime stage — distroless static: no shell, package manager, or OS
# tools an attacker could pivot with after an exploit. CA certs and a
# nonroot user (uid 65532) are baked into the image. This is the
# production target and intentionally the final stage.
FROM gcr.io/distroless/static-debian12:nonroot@sha256:afa5c872c891853ca7fcf1f12c3edb23f7eeef36189728842dd51042ff57f7ab AS runtime

WORKDIR /app

COPY --from=builder /build/lena /app/lena
COPY --from=builder --chown=65532:65532 /data/import /data/import

EXPOSE 8080

ENTRYPOINT ["/app/lena"]

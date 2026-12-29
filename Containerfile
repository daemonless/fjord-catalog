# Multi-stage builder image for running fjord-catalog outside GitHub Actions
# (Forgejo Actions, Woodpecker, cron, or local CLI) with dbuild pre-installed.
FROM golang:1.26-alpine AS builder
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/fjord-catalog .

FROM python:3.12-alpine
ARG DBUILD_REF=main
LABEL org.opencontainers.image.title="fjord-catalog" \
      org.opencontainers.image.description="Static FJORD catalog builder and v1 schema validator" \
      org.opencontainers.image.source="https://github.com/daemonless/fjord-catalog" \
      org.opencontainers.image.licenses="BSD-2-Clause"

RUN apk add --no-cache git ca-certificates && \
    pip install --no-cache-dir PyYAML jinja2 && \
    git clone --depth 1 --branch "${DBUILD_REF}" https://github.com/daemonless/dbuild.git /opt/dbuild && \
    rm -rf /opt/dbuild/.git

COPY --from=builder /out/fjord-catalog /usr/local/bin/fjord-catalog

WORKDIR /work
ENTRYPOINT ["/usr/local/bin/fjord-catalog"]

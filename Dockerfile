# syntax=docker/dockerfile:1
ARG ALPINE_VERSION=3.24
ARG PYTHON_VERSION=3.14-alpine3.23
ARG GO_VERSION=1.27.5-alpine3.24
ARG NODE_VERSION=26.15.1-alpine3.24

FROM node:${NODE_VERSION} AS nodejs

# Sources and dependencies
FROM golang:${GO_VERSION} AS sources

ENV CGO_ENABLED=0 \
    GOTOOLCHAIN=local

WORKDIR /app

COPY go.mod go.sum ./
RUN go mod download

COPY cmd ./cmd
COPY internal ./internal

# Static binaries: api, consumer, scheduler, jinjanate
FROM sources AS build

RUN --mount=type=cache,target=/root/.cache/go-build \
    go build -trimpath -ldflags="-s -w" -o /out/ ./cmd/...

# Pulumi CLI and its plugins. The versions are those requested by internal/drivers: another
# one would be downloaded at runtime. The programs are inline, so no language host is needed.
FROM alpine:${ALPINE_VERSION} AS pulumi

ARG PULUMI_VERSION=3.266.0
ARG PULUMI_AWS_VERSION=6.83.4
ARG PULUMI_GCP_VERSION=8.41.1
ARG PULUMI_OPENSTACK_VERSION=5.7.0
ARG PULUMI_CLOUDFLARE_VERSION=5.49.1
ARG PULUMI_OVH_VERSION=1.6.0
ARG PULUMI_SCALEWAY_VERSION=1.65.0

ENV PATH="/root/.pulumi/bin:${PATH}"

RUN apk add --no-cache bash curl ca-certificates && \
    curl -fsSL https://get.pulumi.com -o /tmp/install.sh && \
    sh /tmp/install.sh --version "${PULUMI_VERSION}" && \
    rm -f /tmp/install.sh /root/.pulumi/bin/pulumi-language-* /root/.pulumi/bin/pulumi-analyzer-*

# In parallel. A plugin which can't be installed fails the build.
RUN set -e; pids=""; \
    install() { pulumi plugin install resource "$@" --exact; }; \
    install aws "${PULUMI_AWS_VERSION}" & pids="$pids $!"; \
    install gcp "${PULUMI_GCP_VERSION}" & pids="$pids $!"; \
    install openstack "${PULUMI_OPENSTACK_VERSION}" & pids="$pids $!"; \
    install cloudflare "${PULUMI_CLOUDFLARE_VERSION}" & pids="$pids $!"; \
    install ovh "${PULUMI_OVH_VERSION}" --server github://api.github.com/ovh/pulumi-ovh & pids="$pids $!"; \
    install scaleway "${PULUMI_SCALEWAY_VERSION}" --server github://api.github.com/pulumiverse & pids="$pids $!"; \
    for pid in $pids; do wait "$pid"; done; \
    test "$(pulumi plugin ls --json | grep -c '"kind": "resource"')" -eq 6

# API image
FROM alpine:${ALPINE_VERSION} AS api

ENV TZ=UTC \
    SLACK_TRIGGER="off" \
    LISTEN_ADDR="0.0.0.0" \
    PATH="/root/.pulumi/bin:${PATH}" \
    PULUMI_DIY_BACKEND_IGNORE_DEPRECATION_ERROR=1 \
    PULUMI_DIY_BACKEND_NO_LEGACY_WARNING=1 \
    WAIT_TIME=10

WORKDIR /app

RUN apk upgrade --no-cache && \
    apk add --no-cache bash ca-certificates curl git tzdata

# The gitness client, for the scion repositories. The machines install the same version.
COPY internal/infra/versions.yml /tmp/
RUN GITNESS_CLI_VERSION="$(sed -nE 's/^gitness_cli_version: *"?([^" ]+).*/\1/p' /tmp/versions.yml)" && \
    arch="$(uname -m | sed 's/x86_64/amd64/;s/aarch64/arm64/')" && \
    curl -fsSL --retry 5 -o /tmp/gitness.tar.gz "https://gitness.cwcloud.tech/oss/gitness/-/releases/v${GITNESS_CLI_VERSION}/downloads/gitness_${GITNESS_CLI_VERSION}_linux_${arch}.tar.gz" && \
    tar -xzf /tmp/gitness.tar.gz -C /usr/local/bin gitness && \
    rm /tmp/gitness.tar.gz /tmp/versions.yml && \
    gitness --version

COPY --from=pulumi /root/.pulumi /root/.pulumi
COPY ansible ./ansible
COPY ansible_script.sh cloud-init.sh.j2 cloud-init.yml.j2 Pulumi.yaml VERSION manifest.json ./
COPY --from=build /out/jinjanate /out/api /usr/local/bin/

EXPOSE 5000

CMD ["api"]

# Scheduler image
FROM alpine:${ALPINE_VERSION} AS scheduler

ENV TZ=UTC \
    SLACK_TRIGGER="off" \
    LISTEN_ADDR="0.0.0.0" \
    WAIT_TIME=10

WORKDIR /app

RUN apk upgrade --no-cache && \
    apk add --no-cache bash ca-certificates curl tzdata

COPY manifest.json ./
COPY --from=build /out/scheduler /usr/local/bin/

CMD ["scheduler"]

# Consumer image, with the runtimes of the functions
FROM python:${PYTHON_VERSION} AS consumer

ENV PYTHONUNBUFFERED=1 \
    PYTHONIOENCODING=UTF-8 \
    TZ=UTC \
    SLACK_TRIGGER="off" \
    LISTEN_ADDR="0.0.0.0" \
    WAIT_TIME=10 \
    PATH="/usr/local/go/bin:${PATH}"

WORKDIR /app

RUN apk upgrade --no-cache && \
    apk add --no-cache bash ca-certificates curl git jq libstdc++ tzdata && \
    mkdir -p /functions

COPY --from=sources /usr/local/go /usr/local/go
COPY --from=nodejs /usr/local/bin/node /usr/local/bin/node

COPY runtime/python/requirements.txt ./runtime/python/
RUN pip install --no-cache-dir --disable-pip-version-check --root-user-action=ignore -r runtime/python/requirements.txt

COPY runtime ./runtime
COPY manifest.json ./
COPY --from=build /out/consumer /usr/local/bin/

CMD ["consumer"]

# Everything is compiled in a layer of its own, for the three images which check the code
FROM sources AS compiled

RUN go build ./...

# Unit tests image
FROM compiled AS unit_tests

RUN apk add --no-cache bash

COPY . .

CMD ["go", "test", "./..."]

# Linter image
FROM compiled AS linter

CMD ["sh", "-c", "files=\"$(gofmt -l cmd internal)\"; if [ -n \"$files\" ]; then echo \"to format with gofmt -w:\"; echo \"$files\"; exit 1; fi; go vet ./..."]

# Scan image
FROM compiled AS code_scanner

ARG GOSEC_VERSION=v2.31.0

RUN go install github.com/securego/gosec/v2/cmd/gosec@${GOSEC_VERSION}

CMD ["gosec", "-quiet", "-exclude-generated", "-severity", "medium", "-confidence", "medium", "./..."]

# `make docker-build` overrides this empty stage with the host's module
# download cache (--build-context gomodcache=...), which the builder reads as
# a local GOPROXY so modules the host already fetched aren't downloaded again.
# Anything missing there, or a plain `docker build`, falls through to the
# network proxy.
FROM scratch AS gomodcache

FROM golang:1.27 AS builder
ENV GOTOOLCHAIN=auto
COPY internal/container/image/corporate-ca.pe[m] /usr/local/share/ca-certificates/corporate-ca.crt
RUN update-ca-certificates
WORKDIR /src
COPY go.mod go.sum ./
# The module and build caches are BuildKit cache mounts, so they persist
# across builds without landing in a layer: a rebuild only fetches what
# changed instead of re-downloading every dependency of the @latest installs.
RUN --mount=type=bind,from=gomodcache,target=/hostmod \
    --mount=type=cache,target=/go/pkg/mod \
    GOPROXY=file:///hostmod,https://proxy.golang.org,direct go mod download
COPY . .
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    go generate ./internal/readme/ && \
    go build -o /loop ./cmd/loop
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    go install github.com/radutopala/ticket/cmd/tk@latest

# The toolchain comes from internal/container/image/base.Dockerfile, shared
# with the release image: `make docker-build` pulls or builds it first.
FROM loop-agent-base:latest
COPY internal/container/image/corporate-ca.pe[m] /usr/local/share/ca-certificates/corporate-ca.crt
RUN update-ca-certificates
# setup.sh runs before the per-build ARGs and the freshly built binaries, so
# its layer stays cached until the script itself changes. The Go caches are
# cache mounts shared with the builder stage, so the script's go installs
# don't hit the network for modules an earlier build already fetched.
COPY internal/container/image/setup.sh .loop/setup.s[h] /usr/local/bin/
RUN --mount=type=secret,id=gitconfig,target=/root/.gitconfig \
    --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    chmod +x /usr/local/bin/setup.sh && /usr/local/bin/setup.sh
ARG LOOP_VERSION=dev
ARG CLAUDE_VERSION=latest
LABEL loop.version="${LOOP_VERSION}" \
      loop.claude_version="${CLAUDE_VERSION}"
RUN curl -fsSL https://claude.ai/install.sh | bash && cp -L ~/.local/bin/claude /usr/local/bin/claude && rm -rf ~/.local/share/claude ~/.local/bin/claude
COPY --from=builder /loop /usr/local/bin/loop
COPY --from=builder /go/bin/tk /usr/local/bin/tk
COPY internal/container/image/entrypoint.sh /usr/local/bin/entrypoint.sh
COPY internal/container/image/agent-bashrc /etc/loop/bashrc
RUN chmod +x /usr/local/bin/entrypoint.sh
ENTRYPOINT ["/usr/local/bin/entrypoint.sh"]
CMD ["claude"]

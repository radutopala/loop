# The toolchain, loop and tk come from base.Dockerfile: Loop pulls or builds
# that image, under this local name, before it builds this one.
FROM loop-agent-base:latest
# Optional, as in base.Dockerfile: a pulled base doesn't have it.
COPY corporate-ca.pe[m] /usr/local/share/ca-certificates/corporate-ca.crt
RUN update-ca-certificates
ARG LOOP_VERSION=main
ARG CLAUDE_VERSION=latest
LABEL loop.version="${LOOP_VERSION}" \
    loop.claude_version="${CLAUDE_VERSION}"
# The installer downloads Claude without retrying, and the download fails
# now and then mid-transfer, so the whole install retries. The script is
# saved first: piped to bash, a failed fetch would run nothing and succeed.
RUN for attempt in 1 2 3; do \
        curl -fsSL --retry 3 --retry-delay 2 --retry-all-errors -o /tmp/claude-install.sh https://claude.ai/install.sh \
        && bash /tmp/claude-install.sh && break; \
        [ "$attempt" = 3 ] && exit 1; \
        sleep $((attempt * 10)); \
    done \
    && rm /tmp/claude-install.sh \
    && cp -L ~/.local/bin/claude /usr/local/bin/claude && rm -rf ~/.local/share/claude ~/.local/bin/claude
COPY setup.sh /usr/local/bin/setup.sh
RUN --mount=type=secret,id=gitconfig,target=/root/.gitconfig chmod +x /usr/local/bin/setup.sh && /usr/local/bin/setup.sh
COPY entrypoint.sh /usr/local/bin/entrypoint.sh
COPY agent-bashrc /etc/loop/bashrc
RUN chmod +x /usr/local/bin/entrypoint.sh
ENTRYPOINT ["/usr/local/bin/entrypoint.sh"]
CMD ["claude"]

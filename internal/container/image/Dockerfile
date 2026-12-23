# The toolchain comes from base.Dockerfile: Loop pulls or builds that image,
# under this local name, before it builds this one.
FROM loop-agent-base:latest
# Optional, as in base.Dockerfile: a pulled base doesn't have it.
COPY corporate-ca.pe[m] /usr/local/share/ca-certificates/corporate-ca.crt
RUN update-ca-certificates
# A release's latest tag comes from the release page's redirect, which has no
# rate limit, and its tarball from the download page. GitHub's pages return a
# 504 or an empty reply now and then, so every request retries on any error,
# and when a page still doesn't answer the tag or the tarball comes from
# GitHub's API instead.
ARG LOOP_VERSION=main
RUN ARCH=$(uname -m | sed 's/aarch64/arm64/' | sed 's/x86_64/amd64/') && \
    gh_curl() { curl -fsSL --retry 3 --retry-delay 2 --retry-all-errors "$@"; } && \
    latest_tag() { \
    gh_curl -I -o /dev/null -w '%{url_effective}' "https://github.com/$1/releases/latest" | sed -n 's#.*/releases/tag/##p' | grep . || \
    gh_curl "https://api.github.com/repos/$1/releases/latest" | sed -n 's/.*"tag_name": *"\([^"]*\)".*/\1/p' | grep .; \
    } && \
    release_asset() { \
    gh_curl -o "$4" "https://github.com/$1/releases/download/$2/$3" || { \
    url=$(gh_curl "https://api.github.com/repos/$1/releases/tags/$2" | awk -v n="\"$3\"" '/"url": *".*\/releases\/assets\//{u=$0} /"name":/ && index($0, n){sub(/.*"url": *"/, "", u); sub(/".*/, "", u); print u; exit}') && \
    [ -n "$url" ] && gh_curl -H 'Accept: application/octet-stream' -o "$4" "$url"; \
    }; \
    } && \
    if [ "$LOOP_VERSION" != "main" ]; then \
    TAG="v${LOOP_VERSION#v}"; \
    else \
    TAG=$(latest_tag radutopala/loop); \
    fi && \
    release_asset radutopala/loop "$TAG" "loop_${TAG#v}_linux_${ARCH}.tar.gz" /tmp/loop.tar.gz && \
    tar -xzf /tmp/loop.tar.gz -C /usr/local/bin loop && rm /tmp/loop.tar.gz && \
    TAG=$(latest_tag radutopala/ticket) && \
    release_asset radutopala/ticket "$TAG" "tk_${TAG#v}_linux_${ARCH}.tar.gz" /tmp/tk.tar.gz && \
    tar -xzf /tmp/tk.tar.gz -C /usr/local/bin tk && rm /tmp/tk.tar.gz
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

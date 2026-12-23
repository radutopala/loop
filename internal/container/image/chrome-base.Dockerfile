# The browser image's base: Chromium and what it needs, which chrome.Dockerfile
# starts FROM as loop-chrome-base. CI publishes it to GHCR for amd64 and arm64
# with each release and weekly, tagged by this file's hash, and Loop pulls the
# tag that matches its own copy. When that pull fails, or this file was edited
# so no published tag matches, Loop builds it here instead.
FROM alpine:latest
# Optional: apk below trusts a corporate-ca.pem beside this file. Alpine has no
# update-ca-certificates until ca-certificates is installed, so it's appended
# to the bundle.
COPY corporate-ca.pe[m] /usr/local/share/ca-certificates/corporate-ca.crt
RUN if [ -f /usr/local/share/ca-certificates/corporate-ca.crt ]; then \
        cat /usr/local/share/ca-certificates/corporate-ca.crt >> /etc/ssl/certs/ca-certificates.crt; \
    fi
# nss-tools supplies certutil, which the entrypoint uses to load any CAs the
# image was built with into Chrome's own NSS trust store.
# dbus supplies dbus-daemon: Chromium probes the bus for a password store and
# a battery, and with no bus at all each probe fails and logs an error.
# chromium-swiftshader supplies libvk_swiftshader.so, the software Vulkan
# driver Chromium looks for when there is no GPU. Without it Chromium still
# runs, but every start logs "Couldn't load Vulkan"/"Found no drivers!" and
# WebGL contexts come back null, so a page that renders through WebGL shows
# the agent nothing.
RUN apk add --no-cache chromium chromium-swiftshader nss nss-tools freetype harfbuzz font-noto-emoji ttf-freefont socat dbus

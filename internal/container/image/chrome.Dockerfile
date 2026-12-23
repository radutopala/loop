# Chromium comes from chrome-base.Dockerfile: Loop pulls or builds that image,
# under this local name, before it builds this one.
FROM loop-chrome-base:latest
# Optional, as in chrome-base.Dockerfile: a pulled base doesn't have it.
# Chromium trusts it through chrome-entrypoint.sh.
COPY corporate-ca.pe[m] /usr/local/share/ca-certificates/corporate-ca.crt
RUN if [ -f /usr/local/share/ca-certificates/corporate-ca.crt ]; then \
        cat /usr/local/share/ca-certificates/corporate-ca.crt >> /etc/ssl/certs/ca-certificates.crt; \
    fi
EXPOSE 9222
COPY chrome-entrypoint.sh /usr/local/bin/chrome-entrypoint.sh
RUN chmod +x /usr/local/bin/chrome-entrypoint.sh
ENTRYPOINT ["/usr/local/bin/chrome-entrypoint.sh"]
CMD ["about:blank"]

# Local MTA profile: a minimal Postfix that accepts mail from the herald
# container on the Compose network and delivers it directly to each
# recipient domain's MX over port 25. Herald signs DKIM before handoff
# (see internal/outbox), so Postfix never signs, relays for anyone else,
# or accepts inbound mail for hosting. See docs/local-mta.md.
FROM debian:bookworm-slim
RUN apt-get update \
 && DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends postfix ca-certificates \
 && rm -rf /var/lib/apt/lists/*
COPY main.cf.tmpl /etc/postfix/main.cf.tmpl
COPY entrypoint.sh /entrypoint.sh
RUN chmod +x /entrypoint.sh && mkdir -p /var/spool/postfix
EXPOSE 25
ENTRYPOINT ["/entrypoint.sh"]

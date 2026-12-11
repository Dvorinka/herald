#!/bin/sh
set -eu
hostname="${HERALD_MTA_HOSTNAME:-mail.example.com}"
sed "s/__HERALD_MTA_HOSTNAME__/${hostname}/g" /etc/postfix/main.cf.tmpl > /etc/postfix/main.cf
postconf -n >/dev/null
# Postfix needs its runtime dirs owned correctly on a fresh volume-less run.
postfix set-permissions >/dev/null 2>&1 || true
exec postfix -c /etc/postfix start-fg

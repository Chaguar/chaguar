#!/bin/sh
# Copyright IBM Corp. All Rights Reserved.
# SPDX-License-Identifier: Apache-2.0

set -eu

node="$1"
port="$2"
source_dir="/root/artifacts/peerOrganizations/peer-org-0/peers/$node.peer-org-0/tls"
tls_dir=$(mktemp -d)
cp "$source_dir/server.crt" "$source_dir/server.key" "$tls_dir/"
chmod 0600 "$tls_dir/server.key"
# The init entrypoint uses a local socket; all TCP clients must use TLS.
printf 'local all all trust
hostssl all all all scram-sha-256
' > "$tls_dir/pg_hba.conf"
chown -R postgres:postgres "$tls_dir"

set -- docker-entrypoint.sh postgres -p "$port" \
  -c ssl=on -c "ssl_cert_file=$tls_dir/server.crt" \
  -c "ssl_key_file=$tls_dir/server.key" -c "hba_file=$tls_dir/pg_hba.conf"

if [ "$node" = committer-db ]; then
  export POSTGRES_PASSWORD=postgres
  "$@" &
  exec run init-db committer
fi
exec "$@"

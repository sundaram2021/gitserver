#!/usr/bin/env bash
# Run from the checkout. Every repository and identity lives in a temporary directory.
set -euo pipefail
umask 077
dir=$(mktemp -d)
pid=
cleanup() {
    if [[ -n "$pid" ]]; then
        kill "$pid" 2>/dev/null || true
        wait "$pid" || true
    fi
    rm -rf -- "$dir"
}
trap cleanup EXIT
go build -o "$dir/mygitserver" ./cmd
cd "$dir"
export PATH="$dir:$PATH" GIT_CONFIG_NOSYSTEM=1 GIT_CONFIG_GLOBAL=/dev/null
export NO_PROXY=127.0.0.1 no_proxy=127.0.0.1
export GIT_AUTHOR_NAME=Demo GIT_COMMITTER_NAME=Demo
export GIT_AUTHOR_EMAIL=demo@example.org GIT_COMMITTER_EMAIL=demo@example.org
openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:P-256 -nodes -days 1 \
    -subj '/CN=GitServer demo CA' -out ca.pem -keyout ca.key 2>setup.log
for role in server client; do
    openssl req -newkey ec -pkeyopt ec_paramgen_curve:P-256 -nodes -subj "/CN=$role" \
        -keyout "$role.key" -out "$role.csr" 2>>setup.log
    printf 'subjectAltName=IP:127.0.0.1\nextendedKeyUsage=%sAuth\nbasicConstraints=CA:FALSE\n' "$role" > ext
    openssl x509 -req -in "$role.csr" -CA ca.pem -CAkey ca.key -CAcreateserial \
        -days 1 -out "$role.pem" -extfile ext 2>>setup.log
done
git init -q --bare -b main api.git
git init -q --bare -b main docs.git
cat > host.json <<JSON
{
  "https": "127.0.0.1:0",
  "users": [{"name":"demo","certificate":"client.pem","metrics":true}],
  "repositories": [
    {"name":"api","path":"$dir/api.git","writers":["demo"]},
    {"name":"docs","path":"$dir/docs.git","readers":["demo"]}
  ]
}
JSON
export GITSERVER_CA=ca.pem GITSERVER_CERT=server.pem GITSERVER_KEY=server.key
echo '$ mygitserver check-config host.json'
mygitserver check-config host.json
echo '$ mygitserver host host.json &'
mygitserver host host.json >server.log 2>&1 &
pid=$!
for i in {1..200}; do
    if grep -q '^https://' server.log; then break; fi
    sleep .05
done
base=$(head -1 server.log)
[[ "$base" == https://127.0.0.1:* ]] || { cat server.log >&2; exit 1; }
echo "$base"
export GIT_SSL_CAINFO="$dir/ca.pem" GIT_SSL_CERT="$dir/client.pem" GIT_SSL_KEY="$dir/client.key"
git init -q -b main source
cd source
echo "Hello from GitServer" > message.txt
git add message.txt
git commit -qm "Ship the API"
git remote add origin "$base/api.git"
echo '$ git push origin main'
git push origin main 2>&1
echo '$ git clone '"$base/api.git review"
git clone "$base/api.git" review 2>&1
echo '$ git -C review log -1 --oneline'
git -C review log -1 --oneline
echo '$ cat review/message.txt'
cat review/message.txt
test "$(git rev-parse HEAD)" = "$(git -C review rev-parse HEAD)"
git -C review fsck --strict
git -C ../api.git fsck --strict
echo "Verified both repositories with git fsck --strict"

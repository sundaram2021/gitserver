# Host private Git repositories

Run one GitServer process with one HTTPS listener and an optional SSH listener. Each repository is an existing bare Git directory. GitServer maps a short name to that directory and starts Git’s own pack commands for authorized requests.

[Set up the host](#set-up-the-host) · [Connect a client](#connect-a-client) · [Monitor](#monitor) · [Operate the service](#operate-the-service)

## Set up the host

Build with Go 1.26 or newer. Install a maintained Git build with HTTPS support on the server and clients. Use a dedicated, unprivileged account that owns the repository directories. The isolated [demo](../scripts/demo.sh) creates disposable identities for local testing.

```bash
go build -trimpath -o ./bin/mygitserver ./cmd
git init --bare -b main /srv/git/api.git
git init --bare -b main /srv/git/docs.git
```

Arrange the following files through your normal certificate and key management process.

- The HTTPS server certificate must include the host name or IP used by clients. The server key and certificate chain must match.
- Supply a dedicated PEM trust bundle for client certificates. Include any issuing intermediates needed for the startup check. List each HTTPS user's public client leaf certificate separately. Keep client private keys on their own machines.
- To enable SSH, supply a private OpenSSH host key and each user's single public key. For a new deployment, create a dedicated host key with `ssh-keygen -t ed25519 -N '' -f /etc/gitserver/host_ed25519`. Protect the file with owner-only access. Distribute the public host key to clients over a trusted channel.

Save the following as `/etc/gitserver/host.json`. This configuration listens on loopback. Set explicit private addresses for remote clients and adjust the URLs below.

```json
{
  "https": "127.0.0.1:9443",
  "ssh": "127.0.0.1:2222",
  "host_key": "/etc/gitserver/host_ed25519",
  "workers": 16,
  "users": [
    {
      "name": "alice",
      "certificate": "/etc/gitserver/alice.pem",
      "ssh_key": "/etc/gitserver/alice.pub"
    },
    {
      "name": "bob",
      "certificate": "/etc/gitserver/bob.pem",
      "ssh_key": "/etc/gitserver/bob.pub"
    },
    {
      "name": "monitor",
      "certificate": "/etc/gitserver/monitor.pem",
      "metrics": true
    }
  ],
  "repositories": [
    {
      "name": "api",
      "path": "/srv/git/api.git",
      "readers": ["bob"],
      "writers": ["alice"]
    },
    {
      "name": "docs",
      "path": "/srv/git/docs.git",
      "writers": ["alice", "bob"]
    }
  ]
}
```

Writers can also read. Omitted users have no repository access. The monitor can scrape metrics without access to either repository. Every listed HTTPS identity can check liveness and readiness. The service rejects duplicate identities, unknown users, repeated grants, duplicate repository paths and unknown JSON fields. Configure a unique name of 1–63 ASCII letters, digits, underscores or hyphens, beginning with a letter or digit. Repository names omit the `.git` suffix.

For HTTPS alone, remove `ssh`, `host_key` and all `ssh_key` fields. At least one HTTPS identity is required. Repository paths must be absolute. Use absolute paths for credentials too, since relative paths are resolved from the process working directory.

```bash
export GITSERVER_CA=/etc/gitserver/client-ca.pem
export GITSERVER_CERT=/etc/gitserver/server.pem
export GITSERVER_KEY=/etc/gitserver/server.key
./bin/mygitserver check-config /etc/gitserver/host.json
./bin/mygitserver host /etc/gitserver/host.json
```

Run the check as the service account. It opens repositories and validates configured keys and certificates without binding ports. Stop and restart the listener to change permissions or rotate identities. A client certificate must match a registered leaf and pass TLS verification on each connection. There is no live revocation lookup. The legacy `GITSERVER_WRITER_CERT` variable only applies to `git-serve` and `serve`.

## Connect a client

Scope the HTTPS identity to the intended Git host. The following setup assumes Alice uses the loopback address from the example and the server certificate has an IP SAN for `127.0.0.1`.

```bash
git config --global http.https://127.0.0.1:9443/.sslCAInfo "$HOME/.config/gitserver/server-ca.pem"
git config --global http.https://127.0.0.1:9443/.sslCert "$HOME/.config/gitserver/alice.pem"
git config --global http.https://127.0.0.1:9443/.sslKey "$HOME/.config/gitserver/alice.key"
git clone https://127.0.0.1:9443/api.git
```

For SSH, install the trusted host public key in `known_hosts` under `[127.0.0.1]:2222`. Load Alice's private key into her SSH agent. The login name must match the configured identity.

```bash
git clone ssh://alice@127.0.0.1:2222/api.git api-ssh
```

Both transports allow new branches and fast-forward updates only. Deleting refs, rewriting a branch and pushing tags are disabled. Use `git push --atomic` for all-or-nothing multi-branch updates. The SSH listener accepts Git fetch and push sessions only, one command per connection. Disable SSH connection sharing for this endpoint.

## Monitor

Use a monitoring identity for Prometheus. A scrape configuration can look like this.

```yaml
scrape_configs:
  - job_name: gitserver
    scheme: https
    static_configs:
      - targets: ["127.0.0.1:9443"]
    tls_config:
      ca_file: /etc/prometheus/gitserver-ca.pem
      cert_file: /etc/prometheus/monitor.pem
      key_file: /etc/prometheus/monitor.key
```

| Signal | Meaning |
| --- | --- |
| `GET /healthz` | The HTTPS listener responds to an authenticated request. |
| `GET /readyz` | Every configured repository has an accessible HEAD and objects directory. Schedule separate integrity checks. |
| `GET /metrics` | Requires a user with `metrics: true`. Returns Prometheus text. |
| `gitserver_active_requests` and `gitserver_workers` | Occupied and available total Git worker slots. |
| `gitserver_request_duration_seconds` | Histogram of request duration including queue time, by transport and operation. |
| `gitserver_errors_total` | Errors on instrumented requests, including permission denials during Git command handling and queue timeouts. |

One Git operation can involve multiple HTTPS requests. HTTP success can still contain a Git-level ref rejection. Use client exit codes and repository verification for end-to-end monitoring. These metrics exclude failed handshakes, unknown HTTPS identities, unknown routes before repository selection and monitoring traffic.

For distributed tracing, set `OTEL_EXPORTER_OTLP_TRACES_ENDPOINT=http://127.0.0.1:4318/v1/traces` before starting the service. Use HTTPS for a remote collector. GitServer sends batched OTLP/HTTP spans and continues incoming W3C trace context over HTTPS. SSH starts its own trace. The queue holds up to 2,048 spans and can drop events during collector outages. The exporter is off by default. Trace attributes include the repository name, transport and status. Restrict collector access accordingly.

## Operate the service

- **Capacity.** The two transports share 16 Git workers by default. Set `workers` from 1 to 128. The host admits up to eight times the worker count in HTTPS operations and separately in SSH connections. Workers wait up to 10 seconds for capacity. Expect HTTP 503 or rejected SSH sessions on overload. Monitor CPU, disk, memory and queue latency before increasing the limit.
- **Storage.** Each in-flight HTTPS push may spool up to 128 MiB before Git unpacks it. Reserve up to 2 GiB of temporary space at 16 workers, plus repository growth. Use a private, capacity-limited temporary directory. Set process, memory, disk and connection limits outside the service. Packs can expand after receipt.
- **Boundaries.** Use a private network. Restrict changes to the configuration, keys, trusted Git hooks and storage directories to operators. A repository's hooks and configuration run in the service's trust boundary. Do not enable symbolic branches, linked worktrees or shallow repositories. Use separate service accounts for mutually untrusted owners.
- **Updates.** Drain incoming requests before sending SIGTERM. Allow at least five minutes for shutdown. Validate the new configuration, then verify readiness and perform a test clone before restoring traffic. Schedule Git maintenance separately.
- **Recovery.** Keep independent backups and test a restore with `git fsck --strict`. The host has no automatic failover or replication. See the [backup procedure](operations.md#backup-and-recovery) and [sample systemd service](../deploy/gitserver.service).

For a Linux deployment, install the executable under `/usr/local/bin/mygitserver`. Adapt the service account and paths in the sample unit before installing it. Keep the key and configuration files readable by the service account and outside writable repository directories.

# GitServer

**Host private Git repositories over HTTPS and SSH with one Go service.** Developers keep using `git clone`, `git fetch` and `git push`. Operators control access in one JSON file.

[![CI](https://github.com/sundaram2021/gitserver/actions/workflows/ci.yml/badge.svg)](https://github.com/sundaram2021/gitserver/actions/workflows/ci.yml) [Try it](#try-it-locally) · [Deploy](docs/hosting.md) · [Benchmarks](#benchmarks) · [CLI](docs/workflows.md#command-reference) · [Recovery](docs/operations.md#backup-and-recovery)

![A GitServer terminal session starts the host, pushes main, clones the repository and verifies the commit.](docs/demo.gif)

## Try it locally

Install Go 1.26+, Git with HTTPS support, Bash and OpenSSL. The demo creates two temporary repositories, starts a local server with disposable certificates, pushes a commit, clones it and checks both copies with `git fsck --strict`. It cleans up on exit.

```bash
git clone https://github.com/sundaram2021/gitserver.git
cd gitserver
bash scripts/demo.sh
```

## Run a private host

Build the binary and follow the [hosting guide](docs/hosting.md) to set up your bare repositories, identities and TLS paths. Validate the configuration before listening for requests.

```bash
go build -trimpath -o ./bin/mygitserver ./cmd
./bin/mygitserver check-config /etc/gitserver/host.json
./bin/mygitserver host /etc/gitserver/host.json
```

| Capability | How it works |
| --- | --- |
| Repository access | Grant each user read or write access per repository. Writers can create branches and push fast-forwards. |
| Standard Git clients | HTTPS with mutual TLS and optional SSH with public keys. Git handles pack negotiation and storage. |
| Operations | Shared worker limit, graceful shutdown, authenticated health checks, Prometheus metrics and optional OpenTelemetry traces. |
| Deployment | Single host with local storage. [Sample systemd service](deploy/gitserver.service) and [backup procedure](docs/operations.md#backup-and-recovery). |

Force pushes, remote branch deletions and tag writes are disabled. Plan for independent backups and downtime during failover. There is no built-in replication.

## Benchmarks

**Completed Git commands per second at 64 concurrent clients** across three rounds. Higher values mean higher throughput.

| HTTPS operation | GitServer | Git HTTP backend | Gitea |
| --- | ---: | ---: | ---: |
| Look up main | 158.30 | 121.37 | 86.75 |
| Clone a bare repository | 25.29 | 28.50 | 21.78 |
| Push a new branch | 48.26 | 69.69 | 8.26 |
| Fetch one new commit | 86.12 | 67.14 | 44.03 |

All 5,888 GitServer operations succeeded. At 128 concurrent clients, the GitServer stress run completed 4,096 lookups and 256 clones. Clone p95 rose from 3.48 seconds at 64 clients to 7.66 seconds at 128. All repository integrity checks passed.

The clients and servers shared a nine-CPU Linux host. Each started with 64 commits and 1 MiB of file content. GitServer and Git 2.56.1 via CGI used mutual TLS. Gitea 29.0.0 used token authentication and SQLite. The results reflect these specific setups and short bursts of traffic.

[Full measurements and methodology](bench/README.md) · [Raw timings](bench/results.json) · [Reproduce the run](bench/run.py)

## Work with local snapshots

The optional CLI stores versioned snapshots in `.mygitserver/`. It supports three-way merges, rebase previews, recovery after interrupted worktree updates and incremental peer sync. New objects use compression when it saves space. Unchanged Git commits retain their original IDs across import and export.

```bash
export PATH="$PWD/bin:$PATH"
(
  cd "$(mktemp -d)" || exit 1
  mygitserver init
  echo "First draft" > story.txt
  mygitserver add story.txt
  mygitserver commit -m "Start the story"
  mygitserver fsck
)
```

The bridge imports up to 65,536 commits within the [size limits](docs/operations.md#resource-limits). Symlinks, submodules and shallow histories are outside its scope. These import limits apply only to the snapshot CLI. [Try a merge or rebase](docs/workflows.md) or [configure a peer](docs/operations.md#gitserver-peers).

## Verify a build

The integration suite uses real Git and OpenSSH clients, ephemeral keys and temporary repositories. Install a C compiler for the race detector.

```bash
go mod verify
go vet ./...
go build ./...
go test -race -count=1 ./...
```

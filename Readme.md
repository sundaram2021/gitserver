# GitServer

[![CI](https://github.com/sundaram2021/gitserver/actions/workflows/ci.yml/badge.svg)](https://github.com/sundaram2021/gitserver/actions/workflows/ci.yml)

**Host a private Git repository over mutual TLS or work locally with a snapshot-based version control CLI written in Go.** Standard Git clients can clone, fetch and push over HTTPS. The CLI can import a Git branch, merge or replay commits, and export it back with the original commit IDs intact for unchanged history.

[Quick start](#quick-start) · [Git round trip](#from-git-to-gitserver-and-back) · [Hosting](#host-a-git-repository) · [CLI reference](docs/workflows.md#command-reference) · [Operations](docs/operations.md) · [Contributing](#contributing)

| I want to | Use |
| --- | --- |
| Clone, fetch and push with an existing Git client | `git-serve` with a **bare Git repository** |
| Track files, resolve conflicts and replay a branch | `init`, `add`, `commit`, `merge` and `rebase` in a **GitServer working directory** |
| Exchange snapshots between GitServer peers | `push` and `pull` with a local path or a `serve` HTTPS endpoint |
| Move history between the two formats | `git-import` and `git-export` with local paths |

## Quick start

Build with Go 1.22.6 or newer. The CLI has no third-party Go dependencies. Native Git operations also need a current, patched Git installation with HTTPS support. The examples use Git 2.30 or newer.

```bash
git clone https://github.com/sundaram2021/gitserver.git
cd gitserver
go build -trimpath -o ./bin/mygitserver ./cmd
export PATH="$PWD/bin:$PATH"
mygitserver --help
```

Record a first snapshot in a new directory. The subshell keeps your shell in the source directory.

```bash
(
  cd "$(mktemp -d)" || exit 1
  mygitserver init
  printf 'First draft\n' > story.txt
  mygitserver add story.txt
  mygitserver commit -m "Start the story"
  mygitserver show story.txt
  mygitserver fsck
)
```

The last two commands print `First draft` and an integrity summary for one branch, one commit and one file object. GitServer keeps its index, objects and branch references in `.mygitserver/`. Use `--worktree` on checkout, merge, pull, import or rebase to update files on disk. By default those commands change history only.

## Host a Git repository

Try a complete HTTPS exchange without setting up certificates. The integration test creates an ephemeral CA and three identities, starts local servers, runs stock Git clients and verifies each bare repository with `git fsck --strict`.

```bash
go test -v -count=1 ./cmd -run '^TestNativeGitHTTPS$'
```

To host your own repository, supply a server certificate valid for your hostname or IP and a dedicated CA for client certificates. Keep the private keys outside the repository. On the server, run the following with your PEM paths.

```bash
git init --bare -b main /srv/git/project.git
export GITSERVER_CA=/etc/gitserver/client-ca.pem
export GITSERVER_CERT=/etc/gitserver/server.pem
export GITSERVER_KEY=/etc/gitserver/server.key
mygitserver git-serve /srv/git/project.git 127.0.0.1:9443
```

This serves one repository at `https://127.0.0.1:9443/repo.git`. **Access defaults to read-only.** Set `GITSERVER_WRITER_CERT` to one authorized client’s public leaf certificate and restart to permit branch creation and fast-forward pushes. Every client must still authenticate with a certificate issued by the trusted CA.

In another shell, connect with standard Git using client-side credentials.

```bash
export GIT_SSL_CAINFO="$HOME/.config/gitserver/server-ca.pem"
export GIT_SSL_CERT="$HOME/.config/gitserver/client.pem"
export GIT_SSL_KEY="$HOME/.config/gitserver/client.key"
git clone https://127.0.0.1:9443/repo.git review
git -C review fetch origin
```

A fresh bare repository is empty until its first push. See the [operations guide](docs/operations.md) for publishing a branch, setting up GitServer peers, key rotation, limits and recovery.

## From Git to GitServer and back

Run this self-contained example from the source directory in Bash. It creates temporary repositories and verifies the original parent ID after the round trip.

```bash
demo=$(mktemp -d)
vcs="$demo/mygitserver"
go build -o "$vcs" ./cmd

git init -b main --object-format=sha1 "$demo/source"
git init --bare -b main --object-format=sha1 "$demo/exchange.git"
printf 'First draft\n' > "$demo/source/story.txt"
git -C "$demo/source" add story.txt
git -C "$demo/source" -c user.name=Demo -c user.email=demo@example.org \
  -c commit.gpgSign=false commit -m "Start in Git"

mkdir "$demo/lab"
cd "$demo/lab"
"$vcs" init
"$vcs" git-import --worktree ../source
printf 'A second line from GitServer\n' >> story.txt
"$vcs" add story.txt
"$vcs" commit -m "Continue in GitServer"
"$vcs" fsck
"$vcs" git-export ../exchange.git

git clone ../exchange.git ../review
git -C ../review log --oneline
cat ../review/story.txt
git -C ../review fsck --strict
test "$(git -C ../review rev-parse HEAD^)" = "$(git -C ../source rev-parse HEAD)"
```

The clone has both lines and two commits. The last check verifies that the parent in the clone has the original Git commit ID. Running `"$vcs" git-import ../exchange.git` again prints `Already up to date`.

## Compatibility

- **Native Git hosting** uses Git’s own `upload-pack` and `receive-pack` with SHA-1 or SHA-256 repositories. The server supports protocol v2 fetches and v0 clients. Only branch updates are accepted for pushes. Non-fast-forward updates, deletions and tag writes are rejected.
- **The local bridge** imports a complete branch from a trusted working or bare repository. Export to a bare repository of the same object format. Unchanged native commits retain exact messages, author information, signature headers and executable flags. Signatures are preserved without verification. New snapshots use `GitServer <gitserver@localhost>`.
- **GitServer snapshots** track regular files, UTF-8 paths and up to two parents. Imported symlinks, submodules, explicit empty subdirectories, shallow histories and linked worktrees are unsupported by the bridge. Use native hosting for histories outside these limits.
- **Merging and replay** use a common ancestor and line-based three-way merge. Conflicts pause for review without inserting markers into working files. Rebase offers a preview and preserves a recovery branch. [Try the guided examples](docs/workflows.md).

## Contributing

Use a supported platform with a C compiler for the race detector and Git with HTTPS support for the integration tests. Run checks from the repository root.

```bash
go mod verify
go vet ./...
go build ./...
go test -race -count=1 ./...
```

The [CLI tests](cmd) launch real processes using isolated repositories and temporary credentials. The [core tests](internal/core) also simulate interrupted updates, corrupt objects, invalid requests and conflicts. Native Git tests skip if Git is missing.

For a bug report, include your OS, Go and Git versions and the smallest reproduction you can share. Remove private data and credentials. For a pull request, include a regression test and update the [command reference](docs/workflows.md#command-reference) for behavior changes.

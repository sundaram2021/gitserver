# GitServer

A Go version-control CLI for recording snapshots, merging branches and exchanging history over the filesystem or mutual TLS. Inspect the entire process through small JSON commit objects and plain-text refs.

**Working files stay in your hands.** Checkout, merge and pull update repository metadata by default. Add `--worktree` to apply changed files on disk. Push always leaves the peer’s working files alone. Use `show` to read a committed file or `export` to create a missing copy. Export refuses to overwrite any file, including a symbolic link.

## Try a three-way merge

Start in the source directory with Go 1.22.6 or newer and a Bash-compatible shell. Build from source. The old binary checked into the project predates this format and can write into real Git metadata.

The following example gives two repositories a common starting point. Each edits a different line of the same file.

```bash
demo=$(mktemp -d)
vcs="$demo/mygitserver"
go build -o "$vcs" ./cmd
mkdir "$demo/alice" "$demo/bob"
cd "$demo/alice"
"$vcs" init
printf 'title\nmiddle\nending\n' > story.txt
"$vcs" add story.txt
"$vcs" commit -m "First draft"

cd "$demo/bob"
"$vcs" init
"$vcs" pull --worktree ../alice
printf 'title\nmiddle\nThe end.\n' > story.txt
"$vcs" add story.txt
"$vcs" commit -m "Finish the story"

cd "$demo/alice"
printf 'A short story\nmiddle\nending\n' > story.txt
"$vcs" add story.txt
"$vcs" commit -m "Give it a title"
"$vcs" pull --worktree ../bob
"$vcs" show story.txt
"$vcs" push ../bob
"$vcs" log
```

The merged snapshot reads as follows.

```text
A short story
middle
The end.
```

The merge has two parents. Both repositories now have that commit and its complete ancestry. Alice’s working file contains the combined result. Bob’s working file still contains his draft because a push only publishes history.

## Resolve a conflict

Continue in Alice's directory. Both branches change the first line this time.

```bash
"$vcs" branch alternate
"$vcs" checkout --worktree alternate
printf 'Title B\nmiddle\nThe end.\n' > story.txt
"$vcs" add story.txt
"$vcs" commit -m "Try title B"
"$vcs" checkout --worktree main
printf 'Title A\nmiddle\nThe end.\n' > story.txt
"$vcs" add story.txt
"$vcs" commit -m "Try title A"
"$vcs" merge alternate || "$vcs" status
"$vcs" show --conflict story.txt
```

The merge returns a nonzero exit code and pauses. The active branch tip, staging area and file on disk stay intact. The conflict view prints the full contents of both versions and the base. You can also inspect each version separately with `show --ours`, `show --theirs` and `show --base`.

Choose one of these paths.

- **Take the other version** with the commands below. Use `--ours` to keep the current branch's version instead.
- **Combine edits manually** by editing the file and using `add story.txt` to record the resolution. Then run `merge --continue`.
- **Cancel** with `merge --abort`. Any manual edits on disk remain yours.

```bash
"$vcs" resolve --theirs story.txt
"$vcs" show --merged story.txt
"$vcs" merge --worktree --continue
"$vcs" show story.txt
```

The final snapshot starts with `Title B`. A conflicted pull uses exactly the same resolution commands.

## Apply changes to working files

Use `checkout --worktree <name>`, `merge --worktree <name>` or `pull --worktree <peer>` to update paths that differ between the old and new snapshots. For a paused merge, specify `merge --worktree --continue` when finishing. A conflict itself never writes markers into working files.

The CLI checks all affected files before installation. It refuses to overwrite local edits, unexpected deletions, untracked files with different content or symlinks. Unrelated edits stay untouched. A clean file removed in the new snapshot disappears from the working tree. For missing files on an unchanged tip, use `export <file>`.

`rm` stages a deletion without removing the file on disk. Continuing the example above, try the following.

```bash
"$vcs" rm story.txt
"$vcs" status
"$vcs" commit -m "Stop tracking the story"
cat story.txt
```

The file remains available as an untracked copy. To cancel a staged deletion before committing, run `add` on the file again.

## Exchange history over HTTPS

To try the complete exchange without supplying credentials, run this integration test from the source directory. It creates temporary certificates, starts a server on the loopback interface, rejects an unauthenticated connection and exercises push, pull, conflict resolution and deletion via separate CLI processes.

```bash
go test -count=1 -v ./cmd -run '^TestHTTPSExchange$'
```

For your own server, build `mygitserver` and put it on your PATH. Initialize a dedicated repository and provision separate server and client PEM certificates with their private keys. Store keys outside the repositories. The server certificate must cover the host or IP used by clients. Set the following environment variables separately on each side.

| Variable | Server | Client |
| --- | --- | --- |
| `GITSERVER_CA` | CA bundle for authorized client certificates | CA bundle for the server certificate |
| `GITSERVER_CERT` | Server certificate chain | Client certificate chain |
| `GITSERVER_KEY` | Server private key | Client private key |

**Every accepted client certificate grants read and write access to the entire served repository.** Use a dedicated client CA and limit access to trusted peers. This version has no per-user or per-branch permissions.

From the server repository, listen on loopback. Substitute your actual certificate locations.

```bash
export GITSERVER_CA=/path/to/client-ca.pem
export GITSERVER_CERT=/path/to/server.pem
export GITSERVER_KEY=/path/to/server.key
mygitserver serve 127.0.0.1:8443
```

From another initialized repository in a second shell, publish an existing local commit to an empty server branch or pull a newer tip.

```bash
export GITSERVER_CA=/path/to/server-ca.pem
export GITSERVER_CERT=/path/to/client.pem
export GITSERVER_KEY=/path/to/client.key
mygitserver push https://127.0.0.1:8443 main
mygitserver pull --worktree https://127.0.0.1:8443 main
```

HTTPS requires TLS 1.3 and client certificates. Plain HTTP and redirects are rejected. Each exchange sends the complete reachable history of the selected branch, bounded to 8 MiB of object bytes, 8,192 objects and a 16 MiB JSON body. Use a filesystem peer for larger histories.

## Command reference

| Command | Behavior |
| --- | --- |
| `init` | Create `.mygitserver/` with an empty `main` branch. Refuse to replace an existing repository. |
| `add <files...>` | Stage current bytes or record manual resolutions during a merge. |
| `rm <files...>` | Stage tracked file deletions and keep working files. |
| `commit -m "message"` | Capture the staged snapshot and advance the current branch. |
| `branch [name]` and `checkout [--worktree] <name>` | List or create branches and switch the active reference. |
| `status` and `diff` | Summarize changes by path. Only status lists untracked files. |
| `show <file>` and `export <file>` | Print committed bytes or create a missing working file. |
| `merge [--worktree] <branch>` | Fast-forward when possible, otherwise use the best common ancestor and both snapshots. |
| `resolve --ours <files...>` and `resolve --theirs <files...>` | Choose a version for each named conflict. |
| `merge --continue` and `merge --abort` | Finish a resolved merge or discard the pending merge state. |
| `push <peer> [branch]` | Publish the current branch to the named peer branch. Reject non-fast-forward updates. |
| `pull [--worktree] <peer> [branch]` | Fetch the named peer branch and integrate it into the current branch. |
| `serve [address:port]` | Serve the current repository over HTTPS. Defaults to `127.0.0.1:8443`. |
| `log` | Walk both parents of every merge and display each reachable commit once. |
| `rebase --dry-run <branch>` | Preview replay candidates without rewriting history. |

Run commands at the repository root. Use simple branch names such as `main` or `feature-1`. Provide file paths relative to that root. The optional remote branch defaults to your current local branch name. For example, `push ../backup release` can create a remote `release` branch. If a push fails, check for a newer remote tip, staged changes, an active merge or a busy repository.

## How it works

- Each commit in `.mygitserver/objects/` records a full file map, a timestamp, a message and a parent. Merge commits add an optional second parent. Existing single-parent JSON commits remain readable.
- Non-overlapping line edits in UTF-8 text can merge automatically. Incompatible overlapping edits, different additions at the same path, binary edits and large comparisons pause for review. Automatic alignment is bounded to 2 MiB and 50,000 newlines per input and two million comparison cells per side.
- During a conflict, `.mygitserver/MERGE.json` holds both original tips, the merge base and pending resolutions. Staged changes block checkout, merge and sync. An active merge blocks new commits and branch switches.
- Filesystem peers must already be initialized. The CLI checks content IDs and transfers only objects reachable from the selected tip. A push also checks the destination index, merge state and branch ancestry. CLI writers acquire an exclusive lock before publishing changes.
- A failed transfer can leave unreferenced objects. Branch tips move only after the required objects are available. Use trusted local directories and keep independent backups.

## Scope and verification

GitServer uses its own snapshot exchange protocol. Native Git clients cannot sync with it. Worktree updates require hard-link support and a single filesystem. They attempt rollback on ordinary errors but cannot guarantee recovery from a process crash. Avoid concurrent edits while applying changes. Rebase remains a read-only preview. Unrelated histories and histories with multiple best merge bases require manual integration. Older builds that mixed `.git` and `.mygitserver` metadata have no automatic migration. Preserve those directories and start fresh.

Run the tests from the source directory. They cover line merging, conflict recovery, both-parent history, corruption checks, path safety, worktree protection, rollback and both filesystem and HTTPS exchanges. The race detector requires a supported platform and C toolchain.

```bash
go test ./...
go test -race ./...
go vet ./...
```

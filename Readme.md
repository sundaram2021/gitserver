# GitServer

A local version-control CLI built in Go. Record file snapshots, merge changes from two branches and exchange history between repositories on disk. Inspect the entire process through small JSON commit objects and plain-text refs.

**Working files stay in your hands.** Checkout, merge, push and pull update repository metadata only. Use `show` to read a committed file or `export` to create a missing copy. Export refuses to overwrite any file, including a symbolic link.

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
"$vcs" pull ../alice
"$vcs" export story.txt
printf 'title\nmiddle\nThe end.\n' > story.txt
"$vcs" add story.txt
"$vcs" commit -m "Finish the story"

cd "$demo/alice"
printf 'A short story\nmiddle\nending\n' > story.txt
"$vcs" add story.txt
"$vcs" commit -m "Give it a title"
"$vcs" pull ../bob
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

The merge has two parents. Both repositories now have that commit and its complete ancestry. Alice's working file still contains her local version. Run `"$vcs" diff` to see which files differ from the new tip.

## Resolve a conflict

Continue in Alice's directory. Both branches change the first line this time.

```bash
"$vcs" branch alternate
"$vcs" checkout alternate
printf 'Title B\nmiddle\nThe end.\n' > story.txt
"$vcs" add story.txt
"$vcs" commit -m "Try title B"
"$vcs" checkout main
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
"$vcs" merge --continue
"$vcs" show story.txt
```

The final snapshot starts with `Title B`. A conflicted pull uses exactly the same resolution commands.

## Command reference

| Command | Behavior |
| --- | --- |
| `init` | Create `.mygitserver/` with an empty `main` branch. Refuse to replace an existing repository. |
| `add <files...>` | Stage current bytes or record manual resolutions during a merge. |
| `commit -m "message"` | Capture the staged snapshot and advance the current branch. |
| `branch [name]` and `checkout <name>` | List or create branches and switch the active reference. |
| `status` and `diff` | Summarize changes by path. Only status lists untracked files. |
| `show <file>` and `export <file>` | Print committed bytes or create a missing working file. |
| `merge <branch>` | Fast-forward when possible, otherwise use the best common ancestor and both snapshots. |
| `resolve --ours <files...>` and `resolve --theirs <files...>` | Choose a version for each named conflict. |
| `merge --continue` and `merge --abort` | Finish a resolved merge or discard the pending merge state. |
| `push <directory> [branch]` | Publish the current branch to the named peer branch. Reject non-fast-forward updates. |
| `pull <directory> [branch]` | Fetch the named peer branch and integrate it into the current branch. |
| `log` | Walk both parents of every merge and display each reachable commit once. |
| `rebase --dry-run <branch>` | Preview replay candidates without rewriting history. |

Run commands at the repository root. Use simple branch names such as `main` or `feature-1`. Provide file paths relative to that root. The optional remote branch defaults to your current local branch name. For example, `push ../backup release` can create a remote `release` branch. A rejected push means the peer has commits you need to integrate first.

## How it works

- Each commit in `.mygitserver/objects/` records a full file map, a timestamp, a message and a parent. Merge commits add an optional second parent. Existing single-parent JSON commits remain readable.
- Non-overlapping line edits in UTF-8 text can merge automatically. Incompatible overlapping edits, different additions at the same path, binary edits and large comparisons pause for review. Automatic alignment is bounded to 2 MiB and 50,000 newlines per input and two million comparison cells per side.
- During a conflict, `.mygitserver/MERGE.json` holds both original tips, the merge base and pending resolutions. Staged changes block checkout, merge and sync. An active merge blocks new commits and branch switches.
- Filesystem peers must already be initialized. The CLI checks content IDs and transfers only objects reachable from the selected tip. A push also checks the destination index, merge state and branch ancestry. CLI writers acquire an exclusive lock before publishing changes.
- A failed transfer can leave unreferenced objects. Branch tips move only after the required objects are available. Use trusted local directories and keep independent backups.

## Scope and verification

This educational format has no Git network protocol, authentication, automated worktree restoration, deletion staging or history rewriting. Unrelated histories and histories with multiple best merge bases require manual integration. Older builds that mixed `.git` and `.mygitserver` metadata have no automatic migration. Preserve those directories and start fresh.

Run the tests from the source directory. They cover line merging, conflict recovery, both-parent history, corruption checks, path safety and a real two-repository CLI exchange. The race detector requires a supported platform and C toolchain.

```bash
go test ./...
go test -race ./...
go vet ./...
```

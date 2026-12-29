# Branches, merges and recovery

These exercises use temporary directories. Run each new example from the [GitServer source directory](../Readme.md) with Go on your PATH. The conflict and deletion exercises continue the first example.

[Merge two drafts](#try-a-three-way-merge) · [Resolve a conflict](#resolve-a-conflict) · [Update files](#apply-changes-to-working-files) · [Replay commits](#replay-a-branch) · [CLI reference](#command-reference)

## Try a three-way merge

From the GitServer source directory, build the binary and create two repositories with a common starting point. This demo only needs Go. Alice and Bob edit different lines of one file.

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

## Replay a branch

Use rebase for an unpublished linear series. This example starts in the source directory and prepares two independent edits.

```bash
demo=$(mktemp -d)
vcs="$demo/mygitserver"
go build -o "$vcs" ./cmd
mkdir "$demo/lab"
cd "$demo/lab"
"$vcs" init
printf 'opening\nmiddle\nending\n' > story.txt
"$vcs" add story.txt
"$vcs" commit -m "Draft"
"$vcs" branch feature
printf 'New opening\nmiddle\nending\n' > story.txt
"$vcs" add story.txt
"$vcs" commit -m "Change opening"
"$vcs" checkout --worktree feature
printf 'opening\nmiddle\nNew ending\n' > story.txt
"$vcs" add story.txt
"$vcs" commit -m "Change ending"
"$vcs" rebase --dry-run main
"$vcs" rebase --worktree --apply main
cat story.txt
"$vcs" branch
```

Both edits appear in `story.txt`. The active branch is still `feature`. The old tip is available on `before-rebase-<first 12 characters of old ID>`. To revisit it, run `checkout --worktree` with the exact backup branch name printed by the CLI.

The preview lists replay candidates without writing objects. Apply replays each change against its original parent using three-way merging. GitServer publishes only after every pick succeeds. A conflict leaves the branch, index and working files intact. Use `merge main` for manual conflict resolution. A simple fast-forward needs no backup. Replay refuses to flatten merge commits or replace an existing backup branch.

See the [operations guide](operations.md) for interrupted updates, consistency checks and backups.

## Command reference

Run `mygitserver --help` for offline usage, including the optional profiling flags.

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
| `serve [--read-only] [address:port]` | Serve the current repository over HTTPS. Defaults to `127.0.0.1:8443`. |
| `log` | Walk both parents of every merge and display each reachable commit once. |
| `git-import [--worktree] <git-path> [branch]` | Integrate a local Git branch using the same conflict handling as pull. |
| `git-export <bare-git-path> [branch]` | Publish the current branch to a bare Git repository with a fast-forward check. |
| `check-config <config.json>` | Validate identities, repository settings and permissions before startup. |
| `host <config.json>` | Host multiple Git repositories over HTTPS and optional SSH. See [hosting](hosting.md). |
| `git-serve <bare-git-path> [host:port]` | Serve native Git at `/repo.git` over mutual TLS. Defaults to `127.0.0.1:9443` and read-only access. |
| `fsck` | Check reachable commits and file objects, references, the index and active merge. |
| `recover` | Finish cleanup after publication or roll back an interrupted worktree update. |
| `rebase --dry-run <branch>` | List linear replay candidates without modifying the repository. |
| `rebase [--worktree] --apply <branch>` | Replay a linear series and retain a backup branch when rewriting history. |

Run GitServer snapshot commands at the repository root. `git-serve` only needs the path to a bare Git repository. Use simple branch names such as `main` or `feature-1`. Provide file paths relative to that root. The optional remote branch defaults to your current local branch name. For example, `push ../backup release` can create a remote `release` branch. If a push fails, check for a newer remote tip, staged changes, an active merge or a busy repository.

## How it works

- Each commit in `.mygitserver/objects/` records a full file map, a timestamp, a message and a parent. Merge commits add an optional second parent. Existing single-parent JSON commits remain readable.
- Non-overlapping line edits in UTF-8 text can merge automatically. Incompatible overlapping edits, different additions at the same path, binary edits and large comparisons pause for review. Automatic alignment is bounded to 2 MiB and 50,000 newlines per input and two million comparison cells per side.
- During a conflict, `.mygitserver/MERGE.json` holds both original tips, the merge base and pending resolutions. Staged changes block checkout, merge and sync. An active merge blocks new commits and branch switches.
- Filesystem peers must already be initialized. The CLI checks content IDs and transfers only objects reachable from the selected tip. A push also checks the destination index, merge state and branch ancestry. CLI writers acquire an exclusive lock before publishing changes.
- A failed transfer can leave unreferenced objects. `fsck` checks reachable objects and leaves unreachable data alone. Branch tips move only after the required objects are available. Use trusted local directories and keep independent backups.

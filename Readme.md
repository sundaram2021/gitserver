# GitServer

A local version-control CLI built in Go. Stage individual files, record snapshots, follow parent links and see how a fast-forward moves a branch without creating a merge commit.

**Experiment in a fresh directory.** The CLI keeps its history under `.mygitserver/`. Checkout and merge change branch references only. They leave your working files untouched. This makes it possible to inspect history without overwriting local edits.

## Try a fast-forward

Use Go 1.22.6 or newer and a Bash-compatible shell. Start from the source directory. Build the current CLI from source because the old executable in the repository predates this storage format.

```bash
demo=$(mktemp -d)
go build -o "$demo/mygitserver" ./cmd
mkdir "$demo/work"
cd "$demo/work"

../mygitserver init
echo "First draft" > story.txt
../mygitserver add story.txt
../mygitserver commit -m "Start the story"

../mygitserver branch ending
../mygitserver checkout ending
echo "The lights came back on." >> story.txt
../mygitserver add story.txt
../mygitserver commit -m "Write the ending"

../mygitserver checkout main
../mygitserver diff
../mygitserver merge ending
../mygitserver log
../mygitserver status
```

After checkout, `diff` reports `story.txt` as modified because the file still contains the ending while `main` points at the first draft. After the merge, both branches point at the same second commit. The history contains exactly two commits and `status` shows no changes.

## Commands

| Command | Behavior |
| --- | --- |
| `init` | Create an empty repository with a `main` branch. Refuse to replace existing metadata. |
| `add <files...>` | Stage each file's current bytes. Later edits remain unstaged. |
| `commit -m "message"` | Save a snapshot and advance only the current branch. |
| `branch [name]` | List branches or create a branch at the current tip. |
| `checkout <branch>` | Change the active branch. Requires an empty staging area. |
| `merge <branch>` | Fast-forward the active branch, report an ancestor as already integrated, or reject divergent histories. Requires an empty staging area. |
| `rebase --dry-run <branch>` | Preview which commits would be replayed, oldest first. History stays unchanged. |
| `log` | Display the active branch's history, newest first. |
| `status` / `diff` | Summarize file changes by name. Only `status` includes untracked files. |

Use simple branch names such as `main` or `feature-1`. Stage regular files with paths relative to the repository root. Run one command at a time from that root.

## Inside a snapshot

- `.mygitserver/index.json` maps staged file paths to their object IDs.
- `.mygitserver/objects/` stores file bytes and JSON commits by content ID. Each commit records its parent, timestamp, message and full file map.
- `.mygitserver/HEAD` names the active branch. Each file under `refs/heads/` holds that branch's latest commit ID.

A fast-forward verifies the ancestry and destination snapshot before updating the branch reference. A failed divergence check leaves both tips intact.

## Scope and compatibility

This is an educational local repository format. It does not support Git wire protocols, remotes, worktree restoration, staging deletions, three-way merging or writing rebased history. Keep separate backups of important files.

Older builds mixed `.git` and `.mygitserver` metadata. There is no automatic migration. Preserve old directories and start a fresh repository with the newly built CLI. Existing Git repositories should continue to be managed with Git.

## Verify

Run these commands from the source directory. Tests use isolated temporary directories and cover snapshot integrity, separation from Git metadata, fast-forwards, divergence and invalid paths.

```bash
go test ./...
go vet ./...
```

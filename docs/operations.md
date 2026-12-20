# Operating GitServer

Choose the protocol to match the client. The listeners are separate processes. Both require TLS 1.3 and verified client certificates. Keep the bind address on loopback for local use or bind to an explicit private interface.

| Listener | Storage | Client | Default write policy |
| --- | --- | --- | --- |
| `git-serve /srv/git/project.git` | A complete bare Git repository | Standard Git at `https://127.0.0.1:9443/repo.git` | Read-only until a writer certificate is pinned |
| `serve` | The current directory’s `.mygitserver/` | GitServer at `https://127.0.0.1:8443` | All trusted clients can push unless you pin a writer or specify `--read-only` |

## Identity and access

Use an unprivileged service account with an explicit trusted PATH. Create a dedicated client CA for each trust boundary. Every accepted client can read the repository’s history. Use separate repositories and CAs when readers need different access. Deploy only trusted directories, Git configuration, hooks and executables. A configured hook can run code as the service user.

| Environment variable | On either server | On a GitServer CLI client |
| --- | --- | --- |
| `GITSERVER_CA` | CA bundle for clients | CA bundle for the server |
| `GITSERVER_CERT` | Server certificate chain with a SAN for the host or IP | Client certificate chain |
| `GITSERVER_KEY` | Server private key | Client private key |
| `GITSERVER_WRITER_CERT` | Optional exact public leaf certificate of one writer | Unused |

All paths refer to PEM files. The writer pin must contain one leaf certificate. A matching certificate still has to pass TLS verification. Store keys outside the host and client repositories. Restrict private key access to its owner. Replace credentials and restart the listener when rotating certificates or changing trust. Rotate the pinned leaf with the writer. There is no live revocation lookup, built-in certificate issuer or per-branch access list.

## Native Git

Start with the [hosting example](../Readme.md#host-a-git-repository). To enable writes, restart with the same CA, server certificate and key plus the writer pin.

```bash
export GITSERVER_WRITER_CERT=/etc/gitserver/writer.pem
mygitserver git-serve /srv/git/project.git 127.0.0.1:9443
```

In a local Git repository containing a `main` branch, publish the first commit and inspect the result. Configure the Git client in a dedicated shell so these credentials apply only to the intended server. Keep certificate verification enabled.

```bash
export GIT_SSL_CAINFO="$HOME/.config/gitserver/server-ca.pem"
export GIT_SSL_CERT="$HOME/.config/gitserver/writer.pem"
export GIT_SSL_KEY="$HOME/.config/gitserver/writer.key"
git remote add private https://127.0.0.1:9443/repo.git
git push private main
git ls-remote private refs/heads/main
```

The URL always ends in `/repo.git`. The server advertises refs and streams pack data through Git’s stateless RPC commands. It accepts new branches and fast-forwards under `refs/heads/`. A push containing a tag, deletion or other namespace is rejected before Git sees the pack. For multiple branches, use `git push --atomic` so Git validates all branch updates as one transaction. Signed **commits** travel in packs. This endpoint accepts ordinary push command lists, excluding signed push certificates and shallow push declarations.

Use full, locally stored repositories without linked worktrees or symbolic branches. Do not add symbolic branches while serving writes. Avoid sharing this directory with other services that can alter repository settings. Schedule Git maintenance separately and monitor repository growth. The service disables automatic maintenance for its RPC processes.

## GitServer peers

The peer protocol exchanges the selected GitServer branch’s reachable snapshots. A push updates the remote branch only. Use `serve --read-only` for a mirror. To allow one writer, configure the four server paths in the identity table and run the following from an initialized repository.

```bash
mygitserver serve 127.0.0.1:8443
```

From a second GitServer directory with at least one commit and the authorized client identity, run the following.

```bash
export GITSERVER_CA=/path/to/server-ca.pem
export GITSERVER_CERT=/path/to/client.pem
export GITSERVER_KEY=/path/to/client.key
mygitserver push https://127.0.0.1:8443 main
mygitserver pull --worktree https://127.0.0.1:8443 main
mygitserver fsck
```

For a local filesystem peer, use its initialized directory path instead of the URL. A rejected push may indicate a divergent branch, staged changes, a pending merge, a busy repository or a certificate without write access. Pull the latest history and [resolve any conflicts](workflows.md#resolve-a-conflict) before retrying.

## Resource limits

| Operation | Limit |
| --- | --- |
| Native Git HTTPS | Four concurrent requests, two minutes for incoming data and two minutes for a Git RPC. The response deadline is five minutes. |
| Git fetch negotiation | 4 MiB per request. Outgoing packs stream from Git. |
| Git push | 128 MiB per request before and after decompression, up to 256 branch commands in the first 1 MiB |
| GitServer peer HTTPS | Two concurrent requests, 8 MiB of raw objects, 8,192 objects and a 16 MiB JSON body |
| Local Git import | 4,096 commits, 32 MiB per object or tree listing and 128 MiB combined for commit bytes, tree listings and unique blobs |

Plan for up to 512 MiB of simultaneous temporary request files, plus space for Git objects and unpacking. Use a private, capacity-limited temporary directory. Apply deployment-specific disk, memory and network quotas to the process and its children. Body limits do not cap the on-disk expansion of a Git pack or the size of an outgoing clone. Restrict network access to trusted clients. The service has no global bandwidth control or high-availability failover.

## Backup and recovery

1. Stop new writes and wait for active requests. Both listeners handle interrupt and termination signals by draining HTTP requests. Confirm no concurrent CLI, editor or Git operation is changing the directory.
2. Back up the entire bare Git repository or the GitServer worktree **including** `.mygitserver/`. Preserve permissions and hard links. Keep a separate protected backup of credentials.
3. Restore into an isolated directory. For native Git use `git -C /path/to/restored.git fsck --strict`. For a GitServer repository run `mygitserver fsck` from its root. Check the expected branch tips and a sample of content before resuming service.

### Interrupted worktree update

GitServer preflights affected paths, stages replacements, records `.mygitserver/WORKTREE.json` and publishes the reference after all file operations succeed. Updates require a single filesystem with hard-link support. A pending journal blocks CLI writes and incoming pushes. Preserve the journal and its `worktree-*` directory.

```bash
mygitserver recover
mygitserver fsck
mygitserver status
```

Recovery rolls back unpublished changes or cleans up a completed update. It refuses to remove an installed file if it was edited or replaced. Save any intervening work separately and inspect the reported paths before retrying. If a merge is still pending, check the branch history before continuing or aborting it. The journal covers process interruption during `--worktree` updates. It does not guarantee recovery from power loss, filesystem damage or simultaneous local edits.

Linux, macOS and supported BSDs release the writer lock when its process exits. On other systems and older installations, a stale `.mygitserver/write.lock` may remain. Only move that file aside after verifying that all writers have exited and taking a backup. Avoid running different GitServer versions against the same repository.

### Bridge and format boundaries

Use the same Git object format at both ends of a round trip. GitServer’s own snapshot IDs retain the existing SHA-1 format. Use trusted inputs and verify signed history separately. Import reads the selected Git branch and ignores unstaged and staged native edits. The optional branch selects the Git ref to integrate into the current GitServer branch. Export checks the existing Git tip before publishing. Failed conversions can leave unreachable objects.

Imported executable flags survive export. Newly recorded files default to non-executable. Worktree updates preserve existing local permissions, and mode-only edits on disk are ignored. Multiple best merge bases and unrelated histories require manual integration. Older builds that mixed `.git` and `.mygitserver` metadata have no automatic migration. Keep original directories intact and start in a fresh repository.

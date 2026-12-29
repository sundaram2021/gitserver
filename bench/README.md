# Git over HTTPS on one Linux host

The benchmark runs real Git clients against three disposable, loopback-only services. The [captured data](results.json) includes every successful latency sample, counts of failed operations and elapsed time for each group.

## Reproduce

Use an unprivileged Linux account, Go 1.26+, Python 3.10+, OpenSSL, Git with its HTTPS helper and CGI backend, and the Gitea 29.0.0 binary on your PATH. Run from the repository root. Keep the machine otherwise idle and allow several minutes.

```bash
python3 bench/run.py --clients 16 64 --rounds 3 --soak 4096 --out /tmp/gitserver-run.json
python3 bench/summarize.py /tmp/gitserver-run.json
```

Choose a new output path on each run. The script builds the host and the [CGI wrapper](baseline/main.go), creates a temporary CA, initializes a private repository in each service and removes test state at exit. Use the wrapper only with disposable test repositories.

## Workload

The initial `main` branch contains 64 commits adding one 16 KiB deterministic binary file each, for 1 MiB of file content. Each timed operation launches a new Git client. The script rotates server order over three rounds at each concurrency. Each host retains earlier branches so all three see the same growing history.

| Operation | What runs inside the timer | Checks after the run |
| --- | --- | --- |
| `ls-remote` | Look up the main branch and check its ID | Client exit status |
| `clone` | Clone every branch into a new bare repository | Main tip and strict repository integrity |
| `push` | Send a new commit with 4 KiB of random data to a unique branch | Read back each successful remote branch ID |
| `fetch` | Fetch the matching new branch into a fresh copy of the original history | Main and update IDs plus strict integrity |

At 16 clients each round runs 128 lookups, 32 clones, 16 pushes and 16 fetches per host. At 64 clients each round runs 128 lookups and 64 of each other operation. The optional final stress phase targets GitServer alone with 128 clients. Its clone workload includes the 240 branches published during the comparison. Each stage also checks the server's bare repository with `git fsck --strict`. Server startup, test data preparation, post-run checks and cleanup are outside the timer.

## Reading the results

Throughput equals successful commands divided by total elapsed wall time for that operation across all rounds. Latencies include Git startup, TLS, negotiation and transfer. Each percentile pools completed client commands. The p95 uses the nearest rank. Failures have their own column and contribute to elapsed time.

GitServer used 16 workers and mutual TLS. The Git baseline ran `git-http-backend` through Go's CGI handler with mutual TLS. Gitea served a private repository with SQLite in WAL mode and authenticated HTTPS requests using a temporary token. Gitea also performs application work such as repository hooks and database updates. This compares complete configurations. Authentication, application features and process overhead differ.

All clients and servers shared one Linux machine with nine visible CPUs. No external network or separate storage tier was involved. The test measures short bursts on small repositories. It does not establish long-term reliability, geographic latency, SSH capacity or performance on large monorepos.

## Measured results

| Clients | Operation | Host | Attempts | Failed | Ops/s | p50 ms | p95 ms |
| ---: | --- | --- | ---: | ---: | ---: | ---: | ---: |
| 16 | ls-remote | Git | 384 | 0 | 64.88 | 227.9 | 362.4 |
| 16 | ls-remote | GitServer | 384 | 0 | 69.82 | 217.0 | 333.5 |
| 16 | ls-remote | Gitea | 384 | 0 | 73.61 | 199.7 | 311.4 |
| 16 | clone | Git | 96 | 0 | 25.23 | 570.9 | 776.1 |
| 16 | clone | GitServer | 96 | 0 | 25.24 | 563.6 | 728.6 |
| 16 | clone | Gitea | 96 | 0 | 27.03 | 491.5 | 681.1 |
| 16 | push | Git | 48 | 0 | 46.39 | 285.6 | 419.8 |
| 16 | push | GitServer | 48 | 0 | 55.88 | 204.2 | 337.2 |
| 16 | push | Gitea | 48 | 0 | 4.16 | 3257.4 | 4443.6 |
| 16 | fetch | Git | 48 | 0 | 48.16 | 209.3 | 473.8 |
| 16 | fetch | GitServer | 48 | 0 | 47.30 | 309.9 | 411.6 |
| 16 | fetch | Gitea | 48 | 0 | 34.47 | 389.8 | 541.8 |
| 64 | ls-remote | Git | 384 | 0 | 121.37 | 368.8 | 1090.8 |
| 64 | ls-remote | GitServer | 384 | 0 | 158.30 | 317.8 | 535.0 |
| 64 | ls-remote | Gitea | 384 | 0 | 86.75 | 596.1 | 1203.3 |
| 64 | clone | Git | 192 | 0 | 28.50 | 2010.8 | 2703.5 |
| 64 | clone | GitServer | 192 | 0 | 25.29 | 1390.5 | 3481.7 |
| 64 | clone | Gitea | 192 | 0 | 21.78 | 2213.4 | 4094.7 |
| 64 | push | Git | 192 | 0 | 69.69 | 651.6 | 965.4 |
| 64 | push | GitServer | 192 | 0 | 48.26 | 1028.8 | 1411.8 |
| 64 | push | Gitea | 192 | 0 | 8.26 | 7023.1 | 7779.8 |
| 64 | fetch | Git | 192 | 0 | 67.14 | 633.9 | 1013.4 |
| 64 | fetch | GitServer | 192 | 0 | 86.12 | 529.3 | 668.6 |
| 64 | fetch | Gitea | 192 | 0 | 44.03 | 1043.4 | 1481.3 |
| 128 | ls-remote | GitServer | 4096 | 0 | 131.43 | 916.0 | 1498.0 |
| 128 | clone | GitServer | 256 | 0 | 17.40 | 6641.9 | 7656.4 |

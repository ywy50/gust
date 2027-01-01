---
kind: report
topic: isolated user uninstall checks
audience: contributors, operators
date: 2027-01-01
---

# User uninstall preserved the rest of a temporary home

Linux amd64, Go 1.27.5, `GOMAXPROCS=2`. The [CLI fixture](../../internal/app/uninstall_test.go) installed a disposable Gust through the source installer. Both preview forms retained the binary. Confirmation removed it and left the parent directory, a neighboring file, cache blob, worker configuration, session fixture and skill symlink intact. Direct removal of the simulated system package and removal through links in either direction were refused.

The [filesystem tests](../../internal/upgrade/uninstall_test.go) exercised replacement before and after locking, hard links, unsafe permissions, cancellation, lock contention and recovery paths. `GUST_TEST_ZIG=zig make check` passed. A targeted race run covered all 78 statements in changed Go blocks against `d266d59`. The Darwin arm64 executable was cross-compiled only. Automatic removal requires Linux running-file verification. No live user installation or worker was involved.

## Reproduce

From the repository root, run the isolated tests as an ordinary Linux user. The tests create their own temporary homes.

```sh
mkdir -p .scratch
scripts/headless.sh go test -race -count=1 -covermode=atomic -coverprofile=.scratch/uninstall.out ./internal/upgrade ./internal/app -run 'Test(Uninstall|UserBinaryRemoval|RefuseUnverifiedRemoval|RunningTestExecutableCannotUninstall|CommandTable|Schema|Completion)'
```

At the feature revision, compare that profile against the implementation base.

```sh
scripts/headless.sh go run ./scripts/changecheck --base d266d59 --require-full .scratch/uninstall.out
```

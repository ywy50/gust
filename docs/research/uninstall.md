---
kind: research
topic: identifying a running Gust installation
audience: contributors
date: 2027-01-01
---

# Identifying the file to remove

The [release installer](../../scripts/release-install.sh) and [source installer](../../scripts/install.sh) both put a single executable named `gust` in the chosen directory. The default is `$HOME/.local/bin`. Neither records a receipt, so file inspection cannot distinguish a direct install from a manually copied binary at that exact path.

| Primary source | Implication |
| --- | --- |
| [Go executable discovery](https://pkg.go.dev/os#Executable) and the installed Go 1.27.5 `os/executable_procfs.go` | An executable path can change. On Linux the name loses the deleted-file suffix. Compare the file itself as well. |
| [Linux process executable](https://man7.org/linux/man-pages/man5/proc_pid_exe.5.html) | Compare the proposed file with the running executable through `/proc/self/exe`. The macOS Go implementation supplies a path. Equivalent identity verification there remains unverified. |
| [File locking](https://man7.org/linux/man-pages/man2/flock.2.html) and [Gust update](../../internal/upgrade/install.go) | Share the updater's nonblocking exclusive lock. Advisory locks cannot exclude arbitrary other writers. |
| [Go directory roots](https://pkg.go.dev/os#Root) | Anchor installation operations to a directory handle. Moving a file into private staging allows another identity check before unlinking it. |

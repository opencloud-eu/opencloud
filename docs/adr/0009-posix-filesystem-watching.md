---
title: "9. Watching the Filesystem of the posix Driver"
---

* Status: proposed
* Deciders: @pbleser-oc
* Date: 2026-12-17

Reference:
[opencloud-eu/reva#1205](https://github.com/opencloud-eu/reva/issues/1205),
[opencloud-eu/reva#1181](https://github.com/opencloud-eu/reva/issues/1181),
[opencloud-eu/reva#1007](https://github.com/opencloud-eu/reva/issues/1007),
[opencloud-eu/reva#852](https://github.com/opencloud-eu/reva/issues/852)

## Context and Problem Statement

The `posix` storage driver keeps its files as plain files and directories, so
admins and other programs can change them directly on disk.

With `watch_fs` enabled, the driver watches its storage root and assimilates
such changes: new, changed, moved and deleted files show up for users, and
sizes and quotas are updated.

On Linux, the default watcher (`watch_type` `inotifywait`) runs
`inotifywait -m -r` from `inotify-tools` as a child process and parses its
output. Other watchers read the change logs of GPFS and CephFS, or events
published on NATS, and only work with those setups.

The `inotifywait` watcher has two kinds of problems:

* **Races while setting up watches.** The kernel's `inotify` isn't recursive:
  every directory needs a watch of its own, and `inotifywait` walks the tree to
  add them. It reads a directory and its subdirectories before it adds the
  watch of the directory itself. A directory created in between is never
  watched ([opencloud-eu/reva#1181](https://github.com/opencloud-eu/reva/issues/1181)),
  and files written into a new directory before its watch exists are missed
  ([opencloud-eu/reva#1007](https://github.com/opencloud-eu/reva/issues/1007),
  upstream since 2021 as
  [inotify-tools/inotify-tools#142](https://github.com/inotify-tools/inotify-tools/issues/142)).
  The order is inside `inotifywait`, so reva can't change it.
* **A child process to manage.** Stale `inotifywait` processes of crashed
  watchers, and a cleanup that killed the processes of other watchers
  ([opencloud-eu/reva#852](https://github.com/opencloud-eu/reva/issues/852),
  [opencloud-eu/reva#1107](https://github.com/opencloud-eu/reva/issues/1107),
  [opencloud-eu/reva#1109](https://github.com/opencloud-eu/reva/issues/1109)).
  Readiness is detected by parsing `Watches established.` from stderr, events
  by parsing CSV from stdout, and `inotify-tools` must be installed.

This ADR records which kernel mechanisms fit the watcher, and which don't. The
choice between keeping `inotifywait` and an `inotify` watcher inside the
`storage-users` process is still open, see [Decision Outcome](#decision-outcome).

## Decision Drivers

* no changes on disk are missed, also while the watches are set up and when
  directories are created and filled right away
* no elevated privileges: the `storage-users` service must run as a regular user,
  also in containers and on Kubernetes without privileged pods
* works on the kernels and distributions OpenCloud supports, through stable
  kernel APIs
* no extra daemons or packages for admins to install and run, which also keeps
  container base images minimal, down to `scratch`
* as little code to maintain in reva as possible: watching files is not a
  central feature of OpenCloud

## Considered Options

### Option 1: `inotifywait` as a child process (today)

`inotifywait` does the recursion. The races above can't be fixed from outside,
and the process handling needs code of its own: an environment variable that
marks our processes, a scan of `/proc` for orphans, parsing stderr and stdout.

`inotify-tools` was rewritten in Rust upstream in September 2026 (the 4.26
series releases every commit that passes CI). The rewrite is a straight port:
its recursive watch still reads a directory before it adds the directory's
watch, so it has the same races. No version of `inotifywait` can recurse in the
kernel, because `inotify` itself isn't recursive.

### Option 2: `inotify` inside the `storage-users` process ("inotify-native")

The watcher uses [the `inotify`
API](https://man7.org/linux/man-pages/man7/inotify.7.html) directly
(`golang.org/x/sys/unix`) and walks the tree itself, adding the watch of a
directory **before** reading it.

Anything created before the watch is in the listing, anything created after it
causes an event. At worst an entry is seen twice, which the scan already
tolerates. The `inotify` file descriptor belongs to the process, so there is
nothing left over when it ends, and readiness is known without parsing
anything.

The cost is the recursion in reva's own code: a map from watch descriptors to
paths, kept up to date on moves (whole subtrees) and deletes, and a rescan when
the kernel's event queue overflows (`IN_Q_OVERFLOW`).

It also starts faster and needs less memory. The prototype
([opencloud-eu/reva#1215](https://github.com/opencloud-eu/reva/pull/1215))
has a benchmark (`BenchmarkWatchStartup`) that starts both watchers on the
same trees, with 10 subdirectories per directory and 2 files in each. It
measures the time until a watcher watches the whole tree, and the memory it
holds then: the resident memory of the `inotifywait` process, or the Go heap
that `inotify-native` adds to `storage-users`. The kernel memory of the
watches is the same for both. On a laptop (Ryzen 7 PRO 8840HS, btrfs), with a
warm page cache:

| directories | `inotifywait`     | `inotify-native`  |
|-------------|-------------------|-------------------|
| 1,110       | 21 ms, 2.1 MB     | 11 ms, 0.18 MB    |
| 11,110      | 171 ms, 4.7 MB    | 113 ms, 1.7 MB    |
| 111,110     | 1.71 s, 30.6 MB   | 1.17 s, 16.4 MB   |

On large trees, `inotify-native` starts about 30 % faster and holds about
half the memory. The benchmark doesn't let it skip the directories below which
everything is ignored (trash, uploads, metadata and the like), which it doesn't
watch in a real storage: there it saves more watches and their events.
A cold page cache wasn't measured: reading the disk then probably makes both
about equally slow.

### Option 3: a Go library that watches recursively

[rjeczalik/notify](https://github.com/rjeczalik/notify) and its fork
[syncthing/notify](https://github.com/syncthing/notify) watch recursively with
`inotify` in the same process.

They would save writing the recursion, but put an external dependency with
little activity upstream into the part that has the races.
[fsnotify](https://github.com/fsnotify/fsnotify) doesn't watch recursively on
Linux: that has been an open issue since 2014
([fsnotify/fsnotify#18](https://github.com/fsnotify/fsnotify/issues/18)).

### Option 4: `fanotify`

[`fanotify`](https://man7.org/linux/man-pages/man7/fanotify.7.html) can watch a
whole filesystem with a single mark (`FAN_MARK_FILESYSTEM`): no tree to walk,
so no races, no delay at startup on large trees, and no limit on the number of
watches (`max_user_watches`).

But filesystem and mount marks need `CAP_SYS_ADMIN`, and turning the file
handles in its events back into paths needs `CAP_DAC_READ_SEARCH`. Without
privileges, `fanotify` only allows marks on single files and directories,
which is no better than `inotify`.

The service can't run with these capabilities, so this would need a privileged
helper process next to it, which brings back the process handling of option 1,
and privileged pods on Kubernetes.

### Option 5: eBPF

eBPF programs attached to the kernel's VFS functions or to BPF LSM hooks can
report every change on the host.

They need `CAP_BPF` and `CAP_PERFMON`, in practice often `CAP_SYS_ADMIN`
(effectively root), a kernel with BTF, and they hook into internal kernel
functions whose signatures change between versions. Resolving the paths of
changes made in other mount namespaces is hard, and a full ring buffer drops
events too. eBPF fits tools that need to filter in the kernel or to know who
made a change, such as security monitors. The `posix` driver only needs to know
what changed below one directory.

### Option 6: the kernel's audit subsystem

An audit watch on a directory (`auditctl -w`) covers the whole tree below it.

But it needs `CAP_AUDIT_CONTROL` and `CAP_AUDIT_READ`, doesn't work in
containers (audit isn't namespaced), and interferes with the host's own audit
rules. It reports system calls instead of "closed after writing", so it can't
tell when a file is complete, and active watches slow down system calls on the
whole host.

### Option 7: Watchman

[Watchman](https://github.com/facebook/watchman) watches recursively with
`inotify` and crawls the tree again after overflows. It is mature, but a C++
daemon that admins would have to install and run next to OpenCloud: the same
kind of dependency as `inotifywait`, only bigger.

It also isn't packaged for Alpine Linux, and is outdated in other
distributions, which makes its installation and maintenance in our OpenCloud
container images cumbersome at best.

### Option 8: a periodic reconciliation scan

Walking the tree on a schedule and comparing it with the stored metadata finds
every change eventually, also changes made from other hosts on network
filesystems, which no kernel notification reports.

On large trees it is too slow and too expensive to be the only mechanism. It
could complement any watcher as a safety net.

This is a feature of its own, regardless of the `inotify` approach.

### Option 9: change logs of the filesystem

Some filesystems record their changes. The `posix` driver already uses them for
GPFS and CephFS, and ZFS ([`zfs
diff`](https://openzfs.github.io/openzfs-docs/man/master/8/zfs-diff.8.html)
between snapshots) and btrfs ([generation
numbers](https://btrfs.readthedocs.io/en/latest/dev/dev-btrfs-design.html))
could be added the same way.

They only cover setups on those filesystems, so they complement the generic
watcher rather than replace it. ZFS can delegate the permissions they need
(`snapshot`, `diff`, `destroy`, `mount`) to a regular user with `zfs allow`,
while btrfs needs `CAP_SYS_ADMIN`, like `fanotify`.

## Decision Outcome

Decided so far:

* The generic watcher of the `posix` driver uses **`inotify`**, without elevated
  privileges (option 1 or 2).
* `fanotify` (option 4), eBPF (option 5) and the audit subsystem (option 6) are
  not used for it: they all need privileges the service must not have. A
  `fanotify` watcher could come later as an additional, optional watch type for
  very large installations, run by a separate privileged helper.
* Watchman (option 7) and recursive Go libraries (option 3) are not used: they
  add an external daemon, or a dependency in the part that matters most.
* Filesystem change logs (option 9) remain watch types for their filesystems,
  next to the generic watcher.

Still open:

* **`inotifywait` (option 1) or `inotify-native` (option 2).**
  `inotify-native` is built as a prototype, as an additional `watch_type`
  `inotify-native` next to `inotifywait`, which stays the default and keeps
  getting fixes meanwhile.
  The decision weighs the size and complexity of the new code, how much fixing
  such code is likely to need over time, whether it fixes the races reliably
  under load, and its startup time and memory use on large trees. The startup
  time and memory are measured, and favor `inotify-native`, see option 2.
* **A reconciliation scan (option 8)** as a safety net next to the watcher.

This ADR is updated once these are decided.

### Implementation Steps

1. Prototype the `inotify-native` watch type in reva
   (`pkg/storage/fs/posix/tree`, Linux only), and compare it with
   `inotifywait` on the same setups.
2. Decide between options 1 and 2, and on the reconciliation scan, and update
   this ADR.
3. If `inotify-native` is chosen: make it the default, and remove the `inotifywait`
   watcher after a transition period.

## References

* [inotify(7)](https://man7.org/linux/man-pages/man7/inotify.7.html)
* [fanotify(7)](https://man7.org/linux/man-pages/man7/fanotify.7.html)
* [inotify-tools](https://github.com/inotify-tools/inotify-tools)

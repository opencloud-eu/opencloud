# Revision cleanup

Every change to a file keeps the previous content as a revision (version).
Without a cleanup, revisions accumulate forever and use up storage.
The revision cleanup deletes old revisions according to a configurable strategy, whenever a file gets a new revision.

It works for the `decomposed`, `decomposeds3` and `posix` storage drivers.
With posix it also covers the revisions created from changes made directly on disk (`enable_fs_revisions`).
For how those drivers are structured, see [`../README.md`](../README.md); for implementation details, see the package documentation in `cleanup.go`.

## Configuration

The options are part of the decomposedfs options and therefore apply to all three drivers.

| Option | Default | Meaning |
|---|---|---|
| `revisions_cleanup_strategy` | `""` (disabled) | Which revisions to delete, see below. Empty or `disabled` keeps all revisions. |
| `revisions_cleanup_strategy_personal` | `""` (the default applies) | The strategy for personal spaces. Empty applies `revisions_cleanup_strategy` to them, `disabled` keeps all their revisions, whatever `revisions_cleanup_strategy` says. |
| `revisions_cleanup_strategy_project` | `""` (the default applies) | The strategy for project spaces, like `revisions_cleanup_strategy_personal`. |
| `revisions_cleanup_async` | `true` | Run the cleanup in background workers, so that it doesn't slow down the upload, restore or change that created the new revision. `false` runs it right away. |
| `revisions_cleanup_async_workers` | `0` (automatic) | Number of background workers. Automatic: half the available CPUs (respecting container CPU limits), at least 2. |
| `revisions_cleanup_async_queue_size` | `0` (automatic) | Number of files that can wait for a background cleanup. Automatic: 64 per worker. |
| `revisions_cleanup_async_queue_full` | `drop` | What happens when the queue is full: `drop` skips the cleanup of that file (logged), it is cleaned up with its next revision; `block` waits for room, up to `revisions_cleanup_async_queue_full_timeout`. |
| `revisions_cleanup_async_queue_full_timeout` | `5s` | How long `block` waits for room at most, after which the cleanup of that file is skipped as with `drop`. `0` waits as long as it takes, so that no cleanup is ever skipped, but then writes can slow down without bound under heavy load. |

An invalid value in any of these options makes the storage driver fail at startup.

Which strategy applies to a file depends on its space (see `Policy` in `policy.go`): the strategy of the space's type if it has one, otherwise `revisions_cleanup_strategy`.
Spaces of any other type than `personal` and `project` always get `revisions_cleanup_strategy`.
A cleanup on demand can replace the strategy of a type for its run, or force one strategy on all spaces instead (see `Request` in `ondemand.go`).

## Strategies

A strategy is a comma separated list of up to three parts.
Each `X` is either

- a plain number, which is a **number of revisions**, always counting from the newest one, or
- a number with a unit suffix, which is a **duration**: `w` weeks, `d` days, `h` hours, `m` minutes, `s` seconds.
  Durations in days or weeks can use an uppercase unit, `D` or `W`, to count from midnight instead of from now:
  `1d` means the last 24 hours, `1D` means since yesterday 00:00, `0D` since today 00:00, in the local time zone of the server (see [Time zone](#time-zone)).

| Strategy | Meaning | Example |
|---|---|---|
| `auto` | Thin out revisions the older they get (see below) | `auto` |
| `X` | Delete everything beyond `X`, no thinning | `10` keeps the 10 newest revisions, `30d` deletes revisions older than 30 days, `0` deletes all revisions |
| `X, auto` | Keep everything within `X`, thin out the older revisions | `14d, auto` |
| `auto, X` | Delete everything beyond `X`, thin out the rest | `auto, 90d`, `auto, 50` |
| `X1, X2` | Keep everything within `X1`, delete everything beyond `X2`; one must be a number and the other a duration | `5, 30d` deletes revisions older than 30 days but always keeps the 5 newest; `7d, 10` keeps at most 10 revisions but never deletes revisions younger than 7 days |
| `X1, auto, X2` | Keep everything within `X1`, delete everything beyond `X2`, thin out in between | `7d, auto, 90d`, `2, auto, 50`, `1D, auto, 30d` |
| `disabled` | Never delete revisions (same as empty) | `disabled` |

Rules worth knowing:

- **`auto` thins out revisions** by keeping one revision per time slot, the oldest one: it holds the content the file had when the slot began. The slots get longer the older the revisions are:

  | Age of the revision | Kept |
  |---|---|
  | last minute | one per 10 seconds |
  | last hour | one per minute |
  | last 24 hours | one per hour |
  | last 30 days | one per day |
  | older | one per week |

  The slots follow the calendar and the clock in the local time zone of the server (see [Time zone](#time-zone)): a day starts at midnight, also on the days with 23 or 25 hours when daylight saving time begins or ends, a week on Monday at midnight, and an hour at the full hour.

- **A number of revisions is a total**, the protected revisions included: `7d, 10` keeps 10 revisions in total, not 10 on top of the ones from the last 7 days. Revisions within the protected range are never deleted, though, even if there are more of them.
- **In `auto, N`, the number `N` applies first, then `auto` thins out what is left.** So `auto, 10` keeps *at most* 10 revisions, usually fewer, and sometimes fewer than `auto` alone: if the 10 newest revisions were all saved within the same minute yesterday, `auto, 10` keeps a single revision, while `auto` keeps one of those plus one per day before. It does *not* mean "thin out first, then keep the 10 newest of what is left". The same goes for a number in `X1, auto, N`.
- **Two values of the same kind are rejected** in `X1, X2`, because one of them would have no effect: `5, 10` is the same as `10`, and `7d, 30d` is the same as `30d`. The error message names the equivalent single value.
- **In `X1, auto, X2` with two values of the same kind, `X1` must be smaller than `X2`**, otherwise `auto` would never apply.
- **`0` deletes all revisions.** Unlike `disable_versioning`, which only stops creating new revisions, this also removes the ones that have accumulated, over time (see [When the cleanup runs](#when-the-cleanup-runs) below).

### Time zone

All times of the cleanup are in the local time zone of the process that runs it: midnight for `D` and `W`, and the slots of `auto`.
That time zone is the one of the `TZ` environment variable, or else the time zone of the system (`/etc/localtime`), or else UTC.
To use UTC on a system with another time zone, run the process with `TZ=UTC`.
Container images often have no time zone configured, and then use UTC.

The times in the reasons of the cleanup (see [Logging](#logging)) are written with their offset to UTC, e.g. `2026-11-19T00:00:00+01:00`.

An on-demand cleanup (`opencloud storage-users revisions cleanup`) runs in a process of its own: give it the same time zone as the server, otherwise it puts revisions into other slots than the server, and decides differently.

## How the age of a revision is measured

A revision's age is the time **it was created**, i.e. when the file was changed and its previous content became the revision, by the clock of the server.
The revisions are also ordered by it, e.g. for a number of revisions to keep.
It is recorded in an attribute of the revision (`user.oc.revision.created`) when the revision is created: by an upload, by a restore, or with `posix` by a change on disk.

It is **not** the time the content of the revision was written, i.e. the modification time the file had before it was changed.
That time is what the revision is named after on disk, and the date the version list shows for it, but whoever writes the file can choose it, e.g. with the `X-OC-Mtime` header of an upload.
If the cleanup went by it, a client could date revisions such that the cleanup deletes other ones: a revision dated just after an existing one would push that one out of its slot of `auto`, and revisions dated years ahead would take the places of a number of revisions to keep, so that every new version would be deleted, also after the client lost access to the file.

For files that sit unchanged for a long time, the two times are far apart:

1. On August 14, a document is saved.
2. Nobody touches it for two months.
3. On October 14, it is changed. A revision is created to keep the previous content. The version list shows it as August 14.
4. The cleanup runs right after the change. The revision counts as created on October 14, a few seconds ago.

So `30d` keeps that revision until November 13, 30 days after it was replaced.

Revisions created before the attribute was introduced don't have it. Their time is estimated as the time they were replaced: the content time of the next newer revision, or the modification time of the file for the newest one, but never later than the current time.

## When the cleanup runs

The cleanup of a file runs after the file got a new revision:

- after an upload replaced an existing file, once the upload is complete (with async postprocessing: once postprocessing finished),
- after a revision was restored; the revision holding the content from before the restore is kept by every cleanup, as long as the file still has the restored content: the next upload or restore, or a change on disk with posix, makes it a revision like any other. Until then, the strategy doesn't apply to it, also not an age limit like `30d`: a file that isn't changed again after a restore keeps this one revision, however old it gets,
- with posix and `enable_fs_revisions`, after a change on disk created a revision.

The cleanup skips a file while an upload to it is still being processed, as that upload may still need its revisions.
Only the latest upload of a file is tracked, though: if an older upload is still being processed after a newer one finished, the cleanup runs anyway.
It then leaves the revision alone that the older upload will write its content into, and doesn't count it.

Files that are never changed again keep their revisions. To clean those up as well, or to apply a different strategy once, the cleanup can also run on demand for whole spaces, folders or files: in OpenCloud with the command `opencloud storage-users revisions cleanup`.

## Metrics

The cleanup exports Prometheus metrics, all named `reva_revision_cleanup_*`.

| Metric | Type | Meaning |
|---|---|---|
| `reva_revision_cleanup_enabled` | gauge | 1 if a strategy is configured, 0 otherwise |
| `reva_revision_cleanup_revisions_deleted_total{space_type}` | counter | Deleted revisions |
| `reva_revision_cleanup_bytes_deleted_total{space_type}` | counter | Total size of the deleted revisions |
| `reva_revision_cleanup_purge_failures_total{space_type}` | counter | Revisions that could not be deleted, which are retried with the file's next revision, and revisions whose blob could not be deleted afterwards, which is left behind (logged with its blob id) |
| `reva_revision_cleanup_queue_full_total{outcome}` | counter | Requests that found the queue full, by `outcome`: `blocked` (the writer waited) or `dropped` (cleanup skipped); a writer that waited until the timeout of `block` counts as both |
| `reva_revision_cleanup_queue_length` | gauge | Files waiting for a background cleanup, including writers waiting for room in a full queue |
| `reva_revision_cleanup_queue_capacity` | gauge | Size of the queue |
| `reva_revision_cleanup_workers` | gauge | Background workers |
| `reva_revision_cleanup_running` | gauge | Files being cleaned up by workers right now |

Things to keep in mind:

- **The counters of deleted revisions are by `space_type`**: `personal`, `project`, or `other` for any other type of space (and when the type can't be read), so that the strategies of the space types can be compared, with at most three series each.
- **The queue holds files, not revisions.** A file waits at most once, however many revisions it got in the meantime, and how many of its revisions get deleted is only decided when a worker processes it.
- **One process can have several queues.** The storageprovider and the dataprovider each create their own storage driver, and with it their own cleanup. The queue and worker gauges are the sum over all of them.
  Because a sum can hide one queue being full while another one is empty, `queue_full_total` counts every request that found its queue full.
  It is the most direct sign that there are too few workers or the queue is too small.
- **On-demand cleanups only count their deletions.** A cleanup of whole spaces, folders or files on demand uses a queue and workers of its own, which the queue, worker and `enabled` metrics leave out, as they describe the cleanup that runs whenever a file gets a new revision. The revisions it deletes are counted in `revisions_deleted_total`, `bytes_deleted_total` and `purge_failures_total`.

Example queries:

```promql
# revisions deleted per second, and storage freed per second, by space type
sum by (space_type) (rate(reva_revision_cleanup_revisions_deleted_total[5m]))
sum by (space_type) (rate(reva_revision_cleanup_bytes_deleted_total[5m]))

# how full the queues are (0..1, can exceed 1 while writers wait for room)
reva_revision_cleanup_queue_length / reva_revision_cleanup_queue_capacity

# requests hitting a full queue, worth an alert if it doesn't stay at 0
sum by (outcome) (rate(reva_revision_cleanup_queue_full_total[5m]))

# how busy the workers are (0..1)
reva_revision_cleanup_running / reva_revision_cleanup_workers

# failed deletions, worth an alert
sum(increase(reva_revision_cleanup_purge_failures_total[1h])) > 0
```

## Logging

- At startup with background workers: one info line `revision cleanup: running in the background` with the strategy, workers, queue size, queue full policy and timeout.
- Per cleaned file: one info line `revision cleanup: purged old revisions` with the strategy (`config`), the number and size of the deleted revisions, and how many revisions the file had. Nothing is logged for files where nothing was deleted.
- Every deleted revision is logged at debug level (`revision cleanup: purged revision`), with its `size` and the `reason`: which rule of the strategy deleted it, and the boundary it was evaluated with. This is particularly useful to understand the time slots of `auto`. Examples:
  - `deleted by "30d": older than 2026-09-14T12:00:00+02:00`
  - `deleted by "10": beyond the 10 newest, counting the 3 protected ones`
  - `deleted by "auto" (last hour): its slot of 1 minute starting 2026-10-14T11:05:00+02:00 already keeps an older revision`
- A revision dated in the future is logged as a warning (`revision cleanup: revision dated in the future, it counts as the newest one`), every time its file is cleaned up, and its reason ends in `dated in the future (...), so it counts as the newest`. Its time is when it was created, by the clock of the server, so this only happens when that clock was set back. Such a revision takes the first places of a number of revisions to keep, and no duration deletes it before its date has passed, which can make the cleanup delete the actual newest revisions instead: check the clock of the server.
- With `drop`, or when `block` gives up after its timeout, a skipped cleanup is logged as a warning; on shutdown, the number of abandoned queued cleanups is logged.

## Limitations

- **Shutdown:** cleanups still waiting in the queue are abandoned when the service stops. They are picked up again with the files' next revisions.

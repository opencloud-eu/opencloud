# Storage-Users

Purpose and description to be added

## Legacy storage drivers

The deprecated `STORAGE_USERS_DRIVER=ocis` and `STORAGE_USERS_DRIVER=s3ng` settings use the `decomposed` and `decomposeds3` drivers respectively, with the legacy metadata prefix (`user.ocis.` on Linux, `ocis.` on FreeBSD). This prefix takes precedence over `OC_METADATA_PREFIX` for these aliases. The legacy `STORAGE_SYSTEM_DRIVER=ocis` setting is treated similarly.

The metadata prefix is process-wide. Services sharing a process must use the same prefix; an installation with legacy user storage and system storage using the native `user.oc.` prefix must run these services in separate processes or otherwise arrange for their metadata prefixes to match before upgrading. Conflicting prefixes fail at startup.

When replacing a legacy driver name in configuration, also configure the legacy metadata prefix explicitly. Do not change the prefix of existing data without migrating it. For separate service processes, configure the prefix on the appropriate service; `OC_METADATA_PREFIX` applies to every service that receives it.

## Graceful Shutdown

You can define a graceful shutdown period for the `storage-users` service.

IMPORTANT: The graceful shutdown period is only applicable if the `storage-users` service runs as standalone service. It does not apply if the `storage-users` service runs as part of the single binary or as single Docker environment. To build an environment where the `storage-users` service runs as a standalone service, you must start two instances, one _without_ the `storage-users` service and one _only with_ the the `storage-users` service. Note that both instances must be able to communicate on the same network.

When hard-stopping OpenCloud, for example with the `kill <pid>` command (SIGKILL), it is possible and likely that not all data from the decomposedfs (metadata) has been written to the storage which may result in an inconsistent decomposedfs. When gracefully shutting down OpenCloud, using a command like SIGTERM, the process will no longer accept any write requests from _other_ services and will try to write the internal open  requests which can take an undefined duration based on many factors. To mitigate that situation, the following things have been implemented:

*   With the value of the environment variable `STORAGE_USERS_GRACEFUL_SHUTDOWN_TIMEOUT`, the `storage-users` service will delay its shutdown giving it time to finalize writing necessary data. This delay can be necessary if there is a lot of data to be saved and/or if storage access/thruput is slow. In such a case you would receive an error log entry informing you that not all data could be saved in time. To prevent such occurrences, you must increase the default value.

*   If a shutdown error has been logged, the command-line maintenance tool to inspect and manipulate node metadata can help to fix the issue. Please contact support for details.

## Blobstore Outages

With async uploads (`OC_ASYNC_UPLOADS=true`, the default), the client gets its response as soon as an upload is stored in the `uploads` folder, and the content is written to the blobstore after postprocessing. If that fails, for example because the S3 endpoint of the `decomposeds3` driver cannot be reached, it is retried `STORAGE_USERS_EVENTS_COMMIT_MAX_RETRIES` times. The first retry waits `STORAGE_USERS_EVENTS_COMMIT_RETRY_BACKOFF`, every further one twice as long as the one before, up to 2 minutes. While the retries last, the file stays in processing. When all retries failed, the upload is rolled back: a new file is removed and an overwritten file gets its previous content back, and clients sync that like any other change. The defaults, 3 retries starting at 5 seconds, bridge an outage of about a minute.

To bridge longer outages, raise the number of retries, for example `STORAGE_USERS_EVENTS_COMMIT_MAX_RETRIES=720` for about 24 hours. Every file that waits for its next retry occupies one of the `STORAGE_USERS_EVENTS_NUM_CONSUMERS` event consumers, and while all of them are busy, the postprocessing results of further uploads wait for a free one. Raise that setting as well, to more than the number of uploads that can be waiting at the same time.

A restart of the `storage-users` service does not resume the retries that were running: those files, and possibly the next one in the queue, stay in processing, also after the blobstore is reachable again. The uploads queued behind them are delivered again after the restart and are committed without help. Once the blobstore is reachable, `opencloud storage-users uploads sessions --processing` lists the ones that are left, and `opencloud storage-users uploads sessions --processing --restart` commits them.

## CLI Commands

For any command listed, use `--help` to get more details and possible options and arguments.

To authenticate CLI commands use:

*   `OC_SERVICE_ACCOUNT_SECRET=<acc-secret>` and
*   `OC_SERVICE_ACCOUNT_ID=<acc-id>`.

The `storage-users` CLI tool uses the default address to establish the connection to the `gateway` service. If the connection fails, check your custom `gateway` service `GATEWAY_GRPC_ADDR` configuration and set the same address in `storage-users` `OC_GATEWAY_GRPC_ADDR` or `STORAGE_USERS_GATEWAY_GRPC_ADDR`.

### Manage Unfinished Uploads

<!-- referencing: [oCIS FS] clean up aborted uploads https://github.com/owncloud/ocis/issues/2622 -->

When using OpenCloud as user storage, a directory named `storage/users/uploads` can be found in the OpenCloud data folder. This is an intermediate directory based on [TUS](https://tus.io) which is an open protocol for resumable uploads. Each upload consists of a _blob_ and a _blob.info_ file. Note that the term _blob_ is just a placeholder.

*   **If an upload succeeds**, the _blob_ file will be moved to the target and the _blob.info_ file will be deleted.

*   **In case of incomplete uploads**, the _blob_ and _blob.info_ files will continue to receive data until either the upload succeeds in time or the upload expires based on the `STORAGE_USERS_UPLOAD_EXPIRATION` variable, see the table below for details.

*   **In case of expired uploads**, the _blob_ and _blob.info_ files will _not_ be removed automatically. Thus a lot of data can pile up over time wasting storage space.

*   **In the rare case of a failure**, after the upload succeeded but the file was not moved to its target location, which can happen when postprocessing fails, the situation is the same as with expired uploads.

Example cases for expired uploads:

*   When a user uploads a big file but the file exceeds the user-quota, the upload can't be moved to the target after it has finished. The file stays at the upload location until it is manually cleared.

*   If the bandwidth is limited and the file to transfer can't be transferred completely before the upload expiration time is reached, the file expires and can't be processed.

*   If the upload was technically successful, but the postprocessing step failed due to an internal error, it will not get further processed. See the procedure **Resume Post-Processing** in the `postprocessing` service documentation for details how to solve this.

The following commands are available to manage unfinished uploads:

```bash
opencloud storage-users uploads <command>
```

```plaintext
COMMANDS:
   delete-stale-nodes Delete (or revert) all nodes in processing state that are not referenced by any upload session
   sessions           Print a list of upload sessions
```

#### Sessions command

The `sessions` command is the entry point for listing, restarting and cleaning unfinished uploads.

**IMPORTANT**
> If not noted otherwise, commands with the `restart` option can also use the `resume` option. This changes behaviour slightly.
>
> * `restart`\
> When restarting an upload, all steps for open items will be restarted, except if otherwise defined.
> * `resume`\
> When resuming an upload, processing will continue unfinished items from their last completed step.

```bash
opencloud storage-users uploads sessions <commandoptions>
```

```
NAME:
   opencloud storage-users uploads sessions - Print a list of upload sessions

USAGE:
   opencloud storage-users uploads sessions [command options]

OPTIONS:
   --id value    filter sessions by upload session id (default: unset)
   --processing  filter sessions by processing status (default: unset)
   --expired     filter sessions by expired status (default: unset)
   --has-virus   filter sessions by virus scan result (default: unset)
   --orphaned    filter sessions by whether their node metadata is unreadable (default: unset)
   --json        output as json (default: false)
   --restart     send restart event for all listed sessions (default: false)
   --resume      send resume event for all listed sessions (default: false)
   --clean       remove uploads (default: false)
   --help, -h    show help
```

This will always output a list of uploads that match the criteria. See Command Examples section.

Some additional information on returned information:
  -  `Offset` is the amount of bytes the server has already received. If `Offset` == `Size` the server has reveived all bytes of the upload.
  -  `Processing` indicates if the uploaded file is currently going through postprocessing.
  -  `Scan Date` and `Scan Result` indicate the scanning status. If `Scan Date` is set and `Scan Result` is empty the file is not virus infected.

#### Command Examples

Command to list ongoing upload sessions

```bash
opencloud storage-users uploads sessions --expired=false --processing=false
```

```plaintext
Not expired sessions:
+--------------------------------------+--------------------------------------+---------+--------+------+--------------------------------------+--------------------------------------+---------------------------+------------+---------------------------+-----------------------+
|                Space                 |              Upload Id               |  Name   | Offset | Size |              Executant               |                Owner                 |          Expires          | Processing |         Scan Date         |      Scan Result      |
+--------------------------------------+--------------------------------------+---------+--------+------+--------------------------------------+--------------------------------------+---------------------------+------------+---------------------------+-----------------------+
| f7fbf8c8-139b-4376-b307-cf0a8c2d0d9c | 5e387954-7313-4223-a904-bf996da6ec0b | foo.txt |      0 | 1234 | f7fbf8c8-139b-4376-b307-cf0a8c2d0d9c | f7fbf8c8-139b-4376-b307-cf0a8c2d0d9c | 2024-01-26T13:04:31+01:00 | false      | 2024-04-24T11:24:14+02:00 |   infected: virus A   |
| f7fbf8c8-139b-4376-b307-cf0a8c2d0d9c | f066244d-97b2-48e7-a30d-b40fcb60cec6 | bar.txt |      0 | 4321 | f7fbf8c8-139b-4376-b307-cf0a8c2d0d9c | f7fbf8c8-139b-4376-b307-cf0a8c2d0d9c | 2024-01-26T13:18:47+01:00 | false      | 2024-04-24T14:38:29+02:00 |                       |
+--------------------------------------+--------------------------------------+---------+--------+------+--------------------------------------+--------------------------------------+---------------------------+------------+---------------------------+-----------------------+
```

The sessions command can also output json

```bash
opencloud storage-users uploads sessions --expired=false --processing=false --json
```

```json
{"id":"5e387954-7313-4223-a904-bf996da6ec0b","space":"f7fbf8c8-139b-4376-b307-cf0a8c2d0d9c","filename":"foo.txt","offset":0,"size":1234,"executant":{"idp":"https://cloud.opencloud.test","opaque_id":"f7fbf8c8-139b-4376-b307-cf0a8c2d0d9c"},"spaceowner":{"opaque_id":"f7fbf8c8-139b-4376-b307-cf0a8c2d0d9c"},"expires":"2024-01-26T13:04:31+01:00","processing":false, "scanDate": "2024-04-24T11:24:14+02:00", "scanResult": "infected: virus A"}
{"id":"f066244d-97b2-48e7-a30d-b40fcb60cec6","space":"f7fbf8c8-139b-4376-b307-cf0a8c2d0d9c","filename":"bar.txt","offset":0,"size":4321,"executant":{"idp":"https://cloud.opencloud.test","opaque_id":"f7fbf8c8-139b-4376-b307-cf0a8c2d0d9c"},"spaceowner":{"opaque_id":"f7fbf8c8-139b-4376-b307-cf0a8c2d0d9c"},"expires":"2024-01-26T13:18:47+01:00","processing":false, "scanDate": "2024-04-24T14:38:29+02:00", "scanResult": ""}
```

The sessions command can also clear and restart/resume uploads. The output is the same as if run without `--clean` or `--restart` flag.
Note: It is recommended to run to command first without the `--clean` (`--processing`) flag to double check which uploads get cleaned (restarted/resumed).

```bash
# cleans all expired uploads regardless of processing and virus state.
opencloud storage-users uploads sessions --expired=true --clean

# resumes all uploads that are processing and are not virus infected
opencloud storage-users uploads sessions --processing=false --has-virus=false --resume
```

Uploads whose node metadata can no longer be read are orphaned: they can never finish
postprocessing, because the destination of the upload cannot be resolved. Such uploads stay
in processing state indefinitely and keep consuming the quota of their space. Use the
`--orphaned` filter to list them, and `--clean` to remove them and release the quota.

```bash
# lists all orphaned upload sessions
opencloud storage-users uploads sessions --orphaned=true

# removes them and releases the quota they consume
opencloud storage-users uploads sessions --orphaned=true --clean
```

Note: `--orphaned` reads the node metadata of every upload session, so it is slower than the
other filters. Cleaning an orphaned session deletes the uploaded bytes, which are the only
copy as long as postprocessing has not finished. Run the command without `--clean` first.


#### Delete Stale Nodes command

This command allows to remove (or revert) nodes that are stale, meaning they are in postprocessing but their upload session is gone.
It will check all nodes that are in postprocessing and find those without an upload session. Then it will delete the node if there are no other versions. If there are other versions, it will instead revert the node to the previous version.
The command reads the decomposed storage directly, so it only finds nodes when the msgpack metadata backend (`.mpk` files) is used. The stale nodes are cleaned up by `DeleteRevision` events, which are consumed by the running `storage-users` service: it needs to be up for the cleanup to actually happen.

```bash
    opencloud storage-users uploads delete-stale-nodes <commandoptions>
```
```plaintext
Delete (or revert) all nodes in processing state that are not referenced by any upload session

Usage:
  opencloud storage-users uploads delete-stale-nodes [flags]

Flags:
      --dry-run          Only show what would be deleted without actually deleting (default true)
  -h, --help             help for delete-stale-nodes
      --spaceid string   Space ID to check for processing nodes (omit to check all spaces)
      --verbose          Enable verbose logging
```

#### Command Examples

Dry run to see what would be deleted (recommended first step)

```bash
opencloud storage-users uploads delete-stale-nodes
```

Set `--dry-run=false` to actually delete the stale nodes

```bash
opencloud storage-users uploads delete-stale-nodes --dry-run=false
```

Use `--verbose` to get more information about what is happening

```bash
opencloud storage-users uploads delete-stale-nodes --dry-run=false --verbose
```


### Check and Inspect the Blobstore

The `blobstore` command group verifies connectivity to the configured blobstore and inspects individual blobs. The `ocis`/`decomposed` and `s3ng`/`decomposeds3` storage drivers are supported.

```bash
opencloud storage-users blobstore <command>
```

```plaintext
COMMANDS:
   check  check blobstore connectivity via an upload/download/delete round-trip
   get    get a blob from the blobstore by ID
```

#### Check

Uploads a random blob, downloads and verifies it, then deletes it. All three steps must succeed.

```bash
opencloud storage-users blobstore check [flags]
```

`--blob-size` sets the random payload size and accepts values such as `64`, `1KB`, `1MB`, or `4MiB` (default: `64` bytes).

```bash
# Check the configured blobstore using the default payload
opencloud storage-users blobstore check

# Use a larger payload
opencloud storage-users blobstore check --blob-size=4MiB
```

#### Get

Downloads a blob to verify that it is readable. Identify the blob by passing the raw path from a log line with `--path`, or by setting `--blob-id` and `--space-id`.

```bash
opencloud storage-users blobstore get [flags]
```

For S3-backed drivers, `--blob-size` can specify the expected size when known. If it is wrong or omitted, the command retries once using the actual size returned by S3.

```bash
# Use a path from an s3ng/decomposeds3 log line
opencloud storage-users blobstore get --path="b19ec764-5398-458a-8ff1-1925bd906999/61/03/ab/c3/-b08a-4556-9937-2bf3065c1202"

# Use a full filesystem path from an ocis/decomposed log line
opencloud storage-users blobstore get --path="/var/lib/opencloud/storage/users/spaces/b1/9ec764-5398-458a-8ff1-1925bd906999/blobs/61/03/ab/c3/-b08a-4556-9937-2bf3065c1202"

# Or provide the space and blob IDs directly
opencloud storage-users blobstore get --space-id=b19ec764-5398-458a-8ff1-1925bd906999 --blob-id=6103abc3-b08a-4556-9937-2bf3065c1202
```

### Manage Trash-Bin Items

This command set provides commands to get an overview of trash-bin items, restore items and purge old items of `personal` spaces and `project` spaces (spaces that have been created manually). `trash-bin` commands require a `spaceID` as parameter.

```bash
opencloud storage-users trash-bin <command>
```

```plaintext
COMMANDS:
   purge-expired  Purge expired trash-bin items
   list           Print a list of all trash-bin items of a space.
   restore-all    Restore all trash-bin items for a space.
   restore        Restore a trash-bin item by ID.
```

#### Purge Expired

*   Purge all expired items from the trash-bin.
    ```bash
    opencloud storage-users trash-bin purge-expired
    ```

The behaviour of the `purge-expired` command can be configured by using the following environment variables.

*   `STORAGE_USERS_PURGE_TRASH_BIN_USER_ID`\
Used to obtain space trash-bin information and takes the system admin user as the default which is the `OC_ADMIN_USER_ID` but can be set individually. It should be noted, that the `OC_ADMIN_USER_ID` is only assigned automatically when using the single binary deployment and must be manually assigned in all other deployments. The command only considers spaces to which the assigned user has access and delete permission.

*   `STORAGE_USERS_PURGE_TRASH_BIN_PERSONAL_DELETE_BEFORE`\
Has a default value of `720h` which equals `30 days`. This means, the command will delete all files older than `30 days`. The value is human-readable. A value of `0` is equivalent to disable and prevents the deletion of `personal space` trash-bin files.

*   `STORAGE_USERS_PURGE_TRASH_BIN_PROJECT_DELETE_BEFORE`\
Has a default value of `720h` which equals `30 days`. This means, the command will delete all files older than `30 days`. The value is human-readable. A value of `0` is equivalent to disable and prevents the deletion of `project space` trash-bin files.

#### List and Restore Trash-Bins Items

Restoring is possible only to the original location. The personal or project `spaceID` is required for the items to be restored. To authenticate the CLI tool use:

```bash
OC_SERVICE_ACCOUNT_SECRET=<acc-secret>
OC_SERVICE_ACCOUNT_ID=<acc-id>
```

The `storage-users` CLI tool uses the default address to establish the connection to the `gateway` service. If the connection fails, check the `GATEWAY_GRPC_ADDR` configuration from your `gateway` service and set the same address to the `storage-users` variable `STORAGE_USERS_GATEWAY_GRPC_ADDR` or globally with `OC_GATEWAY_GRPC_ADDR`.

*   Export the gateway address if your configuration differs from the default
    ```bash
    export STORAGE_USERS_GATEWAY_GRPC_ADDR=127.0.0.1:9142
    ```

*   Print a list of all trash-bin items of a space
    ```bash
    opencloud storage-users trash-bin list [command options] ['spaceID' required]
    ```

The restore option defines the behavior for an item to be restored, when the item name already exists in the target space. Supported options are: `skip`, `replace` and `keep-both`. The default value is `skip`.

When the CLI tool restores the item with the `replace` option, the existing item will be moved to a trash-bin. When the CLI tool restores the item with the `keep-both` option and the designated item already exists, the name of the restored item will be changed by adding a numeric suffix in parentheses. The variable `STORAGE_USERS_CLI_MAX_ATTEMPTS_RENAME_FILE` defines a maximum number of attempts to rename an item.

* Restore all trash-bin items for a space
    ```bash
    opencloud storage-users trash-bin restore-all [command options] ['spaceID' required]
    ```

* Restore a trash-bin item by ID
    ```bash
    opencloud storage-users trash-bin restore [command options] ['spaceID' required] ['itemID' required]
    ```

### Clean Up Old Revisions

Every change to a file keeps its previous content as a revision (version). With `STORAGE_USERS_REVISIONS_CLEANUP_STRATEGY`, the `storage-users` service deletes old revisions according to a cleanup strategy, whenever a file gets a new revision.

The `decomposed`, `decomposeds3` and `posix` storage drivers are supported, with `posix` also for the revisions created from changes on disk.

The default strategy `disabled` keeps all revisions and, as one would expect, does not perform any cleanup process for revisions at all.

Personal spaces and project spaces can have strategies of their own, for example to keep fewer versions of the files of each user than of the files a team works on together:

| Variable | Applies to |
|---|---|
| `STORAGE_USERS_REVISIONS_CLEANUP_STRATEGY` | all spaces that the two below don't apply to |
| `STORAGE_USERS_REVISIONS_CLEANUP_STRATEGY_PERSONAL` | the personal spaces |
| `STORAGE_USERS_REVISIONS_CLEANUP_STRATEGY_PROJECT` | the project spaces |

When `STORAGE_USERS_REVISIONS_CLEANUP_STRATEGY_PERSONAL` or `STORAGE_USERS_REVISIONS_CLEANUP_STRATEGY_PROJECT` is empty, which is the default, `STORAGE_USERS_REVISIONS_CLEANUP_STRATEGY` applies to the spaces of that type. When it is `disabled`, all revisions of the spaces of that type are kept, whatever `STORAGE_USERS_REVISIONS_CLEANUP_STRATEGY` says. No cleanup runs at all only when none of the three has a strategy.

For example, to keep the versions of personal files for 30 days, but always the 5 newest, and to thin out the versions in project spaces and keep them for a year:

```bash
STORAGE_USERS_REVISIONS_CLEANUP_STRATEGY_PERSONAL="5, 30d"
STORAGE_USERS_REVISIONS_CLEANUP_STRATEGY_PROJECT="7d, auto, 52w"
```

Or to clean up only the project spaces, and keep all versions of personal files:

```bash
STORAGE_USERS_REVISIONS_CLEANUP_STRATEGY_PROJECT="auto, 90d"
```

The service only cleans up a file when it gets a new revision, so files that are never changed again keep their revisions.

The `revisions cleanup` command cleans up the revisions of whole spaces, folders or files on demand, to cover those files as well, or to apply a different strategy once, e.g. after changing the strategy or to free storage.

```bash
opencloud storage-users revisions cleanup [flags]
```

The command uses the storage directly, with the configuration of the `storage-users` service, and can run while the service is running. It needs access to the storage and, for the `posix` driver, to NATS. With the single binary, NATS runs within the server: without a running server, the command gives up after 10 seconds. It needs no service account.

The server must learn about the revisions the command deletes, so its file metadata cache must be shared between processes, e.g. with `STORAGE_USERS_FILEMETADATA_CACHE_STORE=nats-js-kv` (see [Caching](#caching); `OC_CACHE_STORE` would set the cache store of all services). With a cache that each process keeps in its own memory, `memory` (the default) or `ocmem`, the server doesn't learn about them. It lists the versions of a file from disk all the same, so a new list is right, but a list that is already open, for example in the Versions panel, keeps showing the deleted versions, and downloading or restoring one of them fails. The command therefore refuses to run with such a cache, unless `--allow-local-cache` is given. A dry run deletes nothing the server would have to learn about: it always keeps a cache of its own in its memory, whatever is configured, so that it doesn't fill the shared cache with the metadata of every file it looks at.

Run the command as the user that OpenCloud runs as, e.g. with `sudo -u opencloud` on a server where OpenCloud runs as the user `opencloud`, or with `docker exec` in its container. The lock files the command creates belong to the user that runs it, with permissions only for that user, so OpenCloud may not be able to lock these files anymore if it was run as another user, e.g. as `root`. Unless it is a dry run, which changes nothing on disk, the command warns when the storage belongs to another user.

#### Strategies

A strategy is a comma-separated list of up to three parts.

Each `X` is either
* a number, which is a number of revisions, always counting from the newest one,
* or a duration with one of the units `w` (weeks), `d` (days), `h` (hours), `m` (minutes) or `s` (seconds).

Durations in days or weeks can use an uppercase unit, `D` or `W`, to count from midnight instead of from now: `1d` means the last 24 hours, `1D` since yesterday 00:00, in the local time zone of the server (see below).

| Strategy | Meaning | Examples |
|---|---|---|
| `auto` | Thin out revisions the older they get: one per 10 seconds in the last minute, one per minute in the last hour, one per hour in the last 24 hours, one per day in the last 30 days, one per week beyond | `auto` |
| `X` | Delete everything beyond `X` | `10`, `30d`, `0` deletes all revisions |
| `X, auto` | Keep everything within `X`, thin out the older revisions | `14d, auto` |
| `auto, X` | Delete everything beyond `X`, thin out the rest | `auto, 90d`, `auto, 50` |
| `X1, X2` | Keep everything within `X1`, delete everything beyond `X2`; one must be a number, the other a duration | `5, 30d`, `7d, 10` |
| `X1, auto, X2` | Keep everything within `X1`, delete everything beyond `X2`, thin out in between | `7d, auto, 90d`, `1D, auto, 30d` |
| `disabled` | Never delete revisions | `disabled` |

A restore keeps the revision of the content it replaced as long as the file has the restored content: the strategy doesn't apply to that one revision, not even an age limit like `30d`, until the file is changed again, by an upload, another restore or, with `posix`, a change on disk.

Note that the age of a revision is the time it was created, i.e. when the file was changed and its previous content became the revision, by the clock of the server. The revisions are also ordered by it, e.g. for a number of revisions to keep. It is not the modification time of the content of the revision, which is the date the version list shows for it, as clients can set that to any time. A document that was unchanged for two months gets a revision that is a few seconds old when it is changed, and e.g. `30d` keeps that revision for 30 days. `auto` keeps the oldest revision of each time slot, which holds the content the file had when the slot began. Revisions created before OpenCloud recorded the time of their creation get an estimate: the time they were replaced, as far as it can be told from the dates of the newer revisions and of the file.

All times of the cleanup are in the local time zone of the server: midnight for `D` and `W`, and the time slots of `auto`, whose days start at midnight, whose weeks start on Monday at midnight, and whose hours start at the full hour, also when daylight saving time begins or ends. That time zone is the one set with the `TZ` environment variable, or else the time zone of the system (`/etc/localtime`), or else UTC: container images often have no time zone configured, and then use UTC. To use UTC on a system with another time zone, set `TZ=UTC`. The `revisions cleanup` command uses its own local time zone in the same way, also for the times it prints: run it with the same time zone as the server, otherwise it puts revisions into other time slots than the server and decides differently.

#### Selecting the Files

Exactly one of these selects the files to clean up:

* `--space <id>`: all files of a space. It can be given several times. The space IDs are accepted as the APIs show them, e.g. `<storage id>$<space id>`. The ID of a file or folder within the space (`<storage id>$<space id>!<node id>`) is rejected: give the space with `--space` and the file or folder with `--path`.
* `--space <id> --path <path>`: only a file or a folder (recursively) within one space, e.g. `--path /Documents`.
* `--all` (`-a`): all files of all spaces, including disabled spaces, which are skipped.
* `--fs-path <path>` (`-p`): a file or a folder (recursively) by its path on disk. Only supported by the `posix` driver.

#### Options

The strategies and the settings of the background workers default to the configured ones and can be overridden for a run. Only `--queue-full` defaults to `block` without a timeout, whatever is configured: the command finds files faster than the workers clean them up, so dropping the files that find the queue full would skip most of them.

| Flag | Default | Meaning |
|---|---|---|
| `--strategy`, `-s` | the configured ones | One strategy for all spaces, see above, instead of the configured strategies, including those of the space types. Without it, every space gets the strategy configured for its type, or `STORAGE_USERS_REVISIONS_CLEANUP_STRATEGY`. The command fails if no strategy is given or configured. |
| `--strategy-personal` | `STORAGE_USERS_REVISIONS_CLEANUP_STRATEGY_PERSONAL` | The strategy for the personal spaces. Can't be combined with `--strategy`. |
| `--strategy-project` | `STORAGE_USERS_REVISIONS_CLEANUP_STRATEGY_PROJECT` | The strategy for the project spaces. Can't be combined with `--strategy`. |
| `--async` | `STORAGE_USERS_REVISIONS_CLEANUP_ASYNC` | Clean up files in background workers while looking for more. |
| `--workers` | `STORAGE_USERS_REVISIONS_CLEANUP_ASYNC_WORKERS` | The number of background workers, `0` for half the available CPUs, at least 2. |
| `--queue-size` | `STORAGE_USERS_REVISIONS_CLEANUP_ASYNC_QUEUE_SIZE` | The number of files that can wait for a worker, `0` for 64 per worker. |
| `--queue-full` | `block` | `block` waits for room in a full queue, `drop` skips the file. |
| `--queue-full-timeout` | `0` | With `block`, skip a file after waiting this long for room, e.g. `10s`. `0` waits as long as it takes. |
| `--dry-run`, `-n` | off | Delete nothing, only print what would be deleted. |
| `--verbose`, `-v` | off | Print every file and every revision, with what was decided about it and why. |
| `--json`, `-j` | off | Print JSON objects, one per line, instead of text. |
| `--timeout`, `-t` | none | Stop the cleanup gracefully after this time, e.g. `30m` or `2h`. |
| `--shuffle` | off | Clean up the spaces, and the files within each folder, in a random order. |
| `--allow-local-cache` | off | Run even though the file metadata cache is kept in the memory of each process, see above. |

By default, the command prints a line for every file whose revisions it deleted, that it could not clean up or that it skipped, with the space ID and the path of the file within the space, and a summary. The files of spaces whose strategy is `disabled`, e.g. as that is the strategy of their type, are left out, and not counted as skipped:

```plaintext
25b69780-5f39-43be-a7ac-a9b9e9fe4230 /Documents/report.odt: deleted 3 of 12 revisions (4.2 MiB)
25b69780-5f39-43be-a7ac-a9b9e9fe4230 /Photos/holiday.jpg: skipped: an upload to the file is still being processed
1520 files in 3 spaces: deleted 3 revisions (4.2 MiB) of 1 file, 1 skipped, 0 failed
```

With `--verbose`, every file is listed with its strategy and where it came from (`--strategy`, `of the space type` or `the default`), and every revision with the decision (`deleted`, `kept` or `protected`), its time, its size and the reason. The time is when the revision was created, see above, which can differ from the date the version list shows for it:

```plaintext
25b69780-5f39-43be-a7ac-a9b9e9fe4230 /dir1/file1 (node 43ca5408-c77b-4d9a-8a3b-d4470b1253b8): would delete 1 of 3 revisions (1.2 KiB), strategy "1, 30d" (of the space type)
  protected 2026-10-15T13:24:35+02:00   1.2 KiB  protected by "1": one of the 1 newest
  kept      2026-10-13T15:24:35+02:00   1.2 KiB  kept by "30d": not older than 2026-09-15T15:24:35+02:00
  deleted   2026-03-29T15:24:35+02:00   1.2 KiB  deleted by "30d": older than 2026-09-15T15:24:35+02:00
```

With `--json`, every file is an object of the `type` `file`, with its `strategy` and its `strategy_source` (`forced`, `space type` or `default`), and with the revisions in `details` when `--verbose` is set, and the last line is an object of the `type` `summary`. The sizes are in bytes. The same run as above:

```json
{"type":"file","space_id":"25b69780-5f39-43be-a7ac-a9b9e9fe4230","node_id":"8a1c0e2f-6b4d-4f7a-9c3e-2d5b7f1a0c94","path":"/Documents/report.odt","dry_run":false,"strategy":"auto, 90d","strategy_source":"default","revisions":12,"deleted":3,"deleted_bytes":4404019,"failed":0}
{"type":"file","space_id":"25b69780-5f39-43be-a7ac-a9b9e9fe4230","node_id":"f3e9d2c1-0a7b-4c8e-b6d5-9e4f1a2b3c7d","path":"/Photos/holiday.jpg","dry_run":false,"skipped":"an upload to the file is still being processed","strategy":"auto, 90d","strategy_source":"default","revisions":0,"deleted":0,"deleted_bytes":0,"failed":0}
{"type":"summary","dry_run":false,"spaces":3,"files":1520,"cleaned":1,"deleted":3,"deleted_bytes":4404019,"skipped":1,"failed":0}
```

With `--verbose` as well, a file object lists its revisions in `details`, here from the dry run above:

```json
{"type":"file","space_id":"25b69780-5f39-43be-a7ac-a9b9e9fe4230","node_id":"43ca5408-c77b-4d9a-8a3b-d4470b1253b8","path":"/dir1/file1","dry_run":true,"strategy":"1, 30d","strategy_source":"space type","revisions":3,"deleted":1,"deleted_bytes":1234,"failed":0,"details":[{"key":"43ca5408-c77b-4d9a-8a3b-d4470b1253b8.REV.2026-10-15T11:24:35.118424081Z","time":"2026-10-15T11:24:35.118424081Z","size":1234,"decision":"protected","reason":"protected by \"1\": one of the 1 newest"},{"key":"43ca5408-c77b-4d9a-8a3b-d4470b1253b8.REV.2026-10-13T13:24:35.118424081Z","time":"2026-10-13T13:24:35.118424081Z","size":1234,"decision":"kept","reason":"kept by \"30d\": not older than 2026-09-15T15:24:35+02:00"},{"key":"43ca5408-c77b-4d9a-8a3b-d4470b1253b8.REV.2026-03-29T13:24:35.118424081Z","time":"2026-03-29T13:24:35.118424081Z","size":1234,"decision":"deleted","reason":"deleted by \"30d\": older than 2026-09-15T15:24:35+02:00"}]}
```

A file that failed has an `error`, and so has a revision in `details` that could not be deleted. When `--timeout` stopped the cleanup, the summary has a `stopped` field with the reason.

Things to keep in mind:

*   **A dry run changes nothing on disk.** It doesn't keep the files locked while it decides, so its decisions are a snapshot: a real run may decide differently for files that change in the meantime.
*   **`--timeout` stops the cleanup gracefully:** the files being cleaned up are finished, the files still waiting for a worker are skipped. It can't interrupt a file that waits for a lock held by another process, though, so the command can run longer than the timeout. Ctrl-C (or `SIGTERM`) stops the cleanup the same way, but counts as a failure, see the exit codes below. A second Ctrl-C ends the command right away, e.g. when it waits for a lock. Use it only when the first one doesn't help: a revision is deleted in two steps, first its entry, then its content (the blob), and if the command ends between them, the blob stays on the storage, unused.
*   **Every run starts over from the beginning.** For regular runs with a timeout, e.g. by a cron job, add `--shuffle`, so that every run starts in a different place and the runs eventually reach all files, also in spaces too large for a single run.

The exit code is `0` when the cleanup is done, `1` if the cleanup or any file failed, or if Ctrl-C (or `SIGTERM`) interrupted it, and `2` if `--timeout` stopped the cleanup before all files were cleaned up, and nothing failed.

#### Metrics

The `storage-users` service exports the metrics of the revisions it deletes, for Prometheus to scrape, among them:

| Metric | Meaning |
|---|---|
| `reva_revision_cleanup_revisions_deleted_total{space_type}` | the number of revisions deleted |
| `reva_revision_cleanup_bytes_deleted_total{space_type}` | their size in bytes |
| `reva_revision_cleanup_purge_failures_total{space_type}` | the number of revisions that could not be deleted |

`space_type` is `personal`, `project` or `other`.

The `revisions cleanup` command counts what it deletes in the same counters, but it runs in a process of its own and ends when it is done, so Prometheus can't scrape it. It can report its runs in two ways, both off by default, and both possible at the same time:

* **With remote write**, to a receiver of the [Prometheus remote write protocol](https://prometheus.io/docs/specs/prw/remote_write_spec/): Prometheus itself, if it runs with [`--web.enable-remote-write-receiver`](https://prometheus.io/docs/prometheus/latest/querying/api/#remote-write-receiver), or [Grafana Mimir](https://grafana.com/docs/mimir/latest/), [Thanos Receive](https://thanos.io/tip/components/receive.md/), [VictoriaMetrics](https://docs.victoriametrics.com/victoriametrics/integrations/prometheus/) or [Grafana Cloud](https://grafana.com/docs/grafana-cloud/send-data/metrics/metrics-prometheus/). The command writes the counters every 15 seconds while it runs and once more at its end, with a `job` label of its own (`opencloud-revisions-cleanup` by default) and an `instance` label (the host name by default). At its end, it also writes what the run counted, as gauges (see below).

  The counters have the same names as those of the server, so a dashboard can show the progress of a run next to the server. To add up what was freed, though, use the gauges of what each run counted for the command: `increase()` only estimates the increase of a counter, and it extrapolates past the last sample of a series. For the server, scraped all the time, that makes little difference, but a run of the command has only a few samples, and `increase()` can count a short run up to half as much again. Each run writes its gauges once, so `sum_over_time()` adds them up exactly. For example, the space freed per day, by the server and by the command, which `job` tells apart:

  ```promql
  sum by (job) (increase(reva_revision_cleanup_bytes_deleted_total{job!="opencloud-revisions-cleanup"}[1d]))
    or sum by (job) (sum_over_time(reva_revision_cleanup_last_run_bytes_deleted[1d]))
  ```

  Stacked in a panel, the height of the stack is the total. To add up both in a single value instead:

  ```promql
    (sum(increase(reva_revision_cleanup_bytes_deleted_total{job!="opencloud-revisions-cleanup"}[1d])) or vector(0))
  + (sum(sum_over_time(reva_revision_cleanup_last_run_bytes_deleted[1d])) or vector(0))
  ```

  The `or vector(0)` keeps the sum when one side has no data, e.g. on a day without a run of the command: `+` gives no result if one of its sides has none. By the type of space:

  ```promql
    sum by (space_type) (increase(reva_revision_cleanup_bytes_deleted_total{job!="opencloud-revisions-cleanup"}[1d]))
  + sum by (space_type) (sum_over_time(reva_revision_cleanup_last_run_bytes_deleted[1d]))
    or sum by (space_type) (increase(reva_revision_cleanup_bytes_deleted_total{job!="opencloud-revisions-cleanup"}[1d]))
    or sum by (space_type) (sum_over_time(reva_revision_cleanup_last_run_bytes_deleted[1d]))
  ```

  Here, the two `or` keep a space type that only one side has. Each run writes its gauges once, at its end, so it counts in the range in which it ended. In Grafana, `[$__range]` instead of `[1d]` gives the total of the time range of the dashboard, and `[$__interval]` a value per point of a time series panel, e.g. per day with a minimum interval of `1d` in its query options. Each point shows the interval that ends at its time, so a point at midnight shows the day before: in a panel with bars, set the bar alignment to "Before" (`barAlignment: -1`), so that each bar is drawn over the interval it counts.

  Prometheus sets the `job` label of the server's metrics itself when it scrapes them, from the `job_name` of its scrape configuration, so its value differs between installations. To select the command or the server in a query, filter by the job of the command, e.g. `job="opencloud-revisions-cleanup"` or `job!="opencloud-revisions-cleanup"`, rather than by the job of the server.

  The counters of each run start at zero, which Prometheus takes as a reset of the counter: `increase()` and `rate()` handle that. The `instance` label keeps the runs on several hosts apart. In a Kubernetes CronJob, the host name is the name of the pod, which changes with every run: set a fixed instance there, e.g. `--metrics-instance cleanup`, so that the series of the runs follow each other. Two runs at the same time with the same labels write into the same series, so their samples don't follow each other in time: Prometheus rejects a write with samples older than those it already has, as a whole.

* **To a file**, at the end of the run, for the [textfile collector](https://github.com/prometheus/node_exporter#textfile-collector) of the [node exporter](https://github.com/prometheus/node_exporter) (`--collector.textfile.directory`): `--metrics-file /var/lib/node_exporter/textfile/opencloud_revisions_cleanup.prom`. The file has no `job` and `instance` labels, as the node exporter adds its own. Each run adds its counts to the counters already in the file, so they only grow, as Prometheus expects of a counter. The file is replaced as a whole, by renaming a new file in the same directory, so the node exporter never reads a partial file. Two runs at the same time both add their counts to the same file, and the one that ends last replaces it, so the counts of the other one are lost. Don't let runs overlap, e.g. with `flock -n /run/opencloud-revisions-cleanup.lock opencloud storage-users revisions cleanup ...` in the cron job.

At the end of a run, the command adds gauges about the run:

| Metric | Meaning |
|---|---|
| `reva_revision_cleanup_last_run_timestamp_seconds` | when the last run ended, in seconds since the epoch |
| `reva_revision_cleanup_last_success_timestamp_seconds` | when the last run ended that didn't fail; a run stopped by `--timeout` counts as a success |
| `reva_revision_cleanup_last_run_duration_seconds` | how long the last run took |
| `reva_revision_cleanup_last_run_outcome{outcome}` | `1` for the outcome of the last run, `done`, `failed` or `stopped`, `0` for the other two |
| `reva_revision_cleanup_last_run_revisions_deleted{space_type}` | the number of revisions the last run deleted; only with remote write |
| `reva_revision_cleanup_last_run_bytes_deleted{space_type}` | their size in bytes; only with remote write |
| `reva_revision_cleanup_last_run_purge_failures{space_type}` | the number of revisions the last run could not delete; only with remote write |

The gauges of what the last run counted are only written with remote write, not to the file: the node exporter reads the file again on every scrape, so that `sum_over_time()` would count a run once per scrape. The counters in the file add up over the runs, which `increase()` handles well.

With remote write, these gauges are written only once per run. A plain query only finds a value for the 5 minutes Prometheus looks back by default, so query them with a range that covers the time between two runs. For example, an alert when no run succeeded for two days, also when no run reported at all:

```promql
time() - last_over_time(reva_revision_cleanup_last_success_timestamp_seconds{job="opencloud-revisions-cleanup"}[3d]) > 2 * 86400
  or absent_over_time(reva_revision_cleanup_last_success_timestamp_seconds{job="opencloud-revisions-cleanup"}[3d])
```

A failed write of the metrics, e.g. when the receiver can't be reached, is logged as a warning and doesn't change the result or the exit code of the cleanup. A setting that can't be used, e.g. an invalid URL or a missing password file, is an error, though: the command stops before it cleans up anything, so that the broken setting shows at once. A dry run deletes nothing and writes no metrics.

| Flag | Environment variable | Meaning |
|---|---|---|
| `--remote-write-url` | `STORAGE_USERS_REVISIONS_CLEANUP_METRICS_REMOTE_WRITE_URL` | The URL of the remote write receiver, e.g. `http://prometheus:9090/api/v1/write`. |
| `--remote-write-username` | `STORAGE_USERS_REVISIONS_CLEANUP_METRICS_REMOTE_WRITE_USERNAME` | The username for basic auth. |
| | `STORAGE_USERS_REVISIONS_CLEANUP_METRICS_REMOTE_WRITE_PASSWORD` | The password for basic auth. |
| `--remote-write-password-file` | `STORAGE_USERS_REVISIONS_CLEANUP_METRICS_REMOTE_WRITE_PASSWORD_FILE` | A file with the password, instead. |
| | `STORAGE_USERS_REVISIONS_CLEANUP_METRICS_REMOTE_WRITE_BEARER_TOKEN` | A bearer token, instead of basic auth. |
| `--remote-write-bearer-token-file` | `STORAGE_USERS_REVISIONS_CLEANUP_METRICS_REMOTE_WRITE_BEARER_TOKEN_FILE` | A file with the bearer token, instead. |
| `--remote-write-ca-file` | `STORAGE_USERS_REVISIONS_CLEANUP_METRICS_REMOTE_WRITE_CA_FILE` | The certificates of the authorities to trust for an `https` URL, instead of those of the system. |
| `--remote-write-insecure` | `STORAGE_USERS_REVISIONS_CLEANUP_METRICS_REMOTE_WRITE_INSECURE` | Don't verify the certificate of an `https` URL. Only for tests. |
| `--metrics-job` | `STORAGE_USERS_REVISIONS_CLEANUP_METRICS_JOB` | The `job` label, `opencloud-revisions-cleanup` by default. |
| `--metrics-instance` | `STORAGE_USERS_REVISIONS_CLEANUP_METRICS_INSTANCE` | The `instance` label, the host name by default. |
| `--metrics-file` | `STORAGE_USERS_REVISIONS_CLEANUP_METRICS_FILE` | The file for the textfile collector. |

The password and the token have no flags, as the arguments of a command can be seen by all users of the system, e.g. with `ps`. A newline at the end of a file with a secret is ignored. A flag replaces the environment variable, and a file given as a flag also replaces a password or token given as an environment variable.

#### Command Examples

```bash
# show what a strategy would delete in all spaces, with the reason for every revision
opencloud storage-users revisions cleanup --all --strategy "auto, 90d" --dry-run --verbose

# keep only the 10 newest revisions of the files in a folder of a space
opencloud storage-users revisions cleanup --space 25b69780-5f39-43be-a7ac-a9b9e9fe4230 --path /Documents --strategy 10

# clean up a folder by its path on disk, with the posix driver
opencloud storage-users revisions cleanup --fs-path /var/lib/opencloud/storage/users/projects/25b69780-5f39-43be-a7ac-a9b9e9fe4230/Documents

# show what a stricter strategy for project spaces would delete; the other spaces keep the configured one
opencloud storage-users revisions cleanup --all --strategy-project "7d, auto, 52w" --dry-run --verbose

# a nightly cron job: the configured strategies, at most one hour, in a random order
opencloud storage-users revisions cleanup --all --timeout 1h --shuffle

# the same with the short flags
opencloud storage-users revisions cleanup -a -t 1h --shuffle

# the nightly cron job, reporting to Prometheus with remote write
opencloud storage-users revisions cleanup --all --timeout 1h --shuffle --remote-write-url http://prometheus:9090/api/v1/write

# the nightly cron job, reporting to the textfile collector of the node exporter
opencloud storage-users revisions cleanup --all --timeout 1h --shuffle --metrics-file /var/lib/node_exporter/textfile/opencloud_revisions_cleanup.prom
```

## Caching

The `storage-users` service caches stat, metadata and uuids of files and folders via the configured store in `STORAGE_USERS_FILEMETADATA_CACHE_STORE` and `STORAGE_USERS_ID_CACHE_STORE`. Possible stores are:
  -   `memory`: Basic in-memory store.
  -   `nats-js-kv`: Stores data using key-value-store feature of [nats jetstream](https://docs.nats.io/nats-concepts/jetstream/key-value-store). This is the default.
  -   `noop`: Stores nothing. Useful for testing. Not recommended in production environments.

Other store types may work but are not supported currently.

The `posix` driver, which is the default, only supports `nats-js-kv` for `STORAGE_USERS_ID_CACHE_STORE` and refuses to start with any other store. `STORAGE_USERS_ID_CACHE_STORE` falls back to `OC_CACHE_STORE`, so if `OC_CACHE_STORE` is set to something else, set `STORAGE_USERS_ID_CACHE_STORE=nats-js-kv` and `STORAGE_USERS_ID_CACHE_STORE_NODES` to the nats address (usually the same as `OC_EVENTS_ENDPOINT`) explicitly.

Note: The service can only be scaled if not using `memory` store and the stores are configured identically over all instances!

Note that if you have used one of the deprecated stores, you should reconfigure to one of the supported ones as the deprecated stores will be removed in a later version.

Store specific notes:
  -   When using `nats-js-kv` it is recommended to set `OC_CACHE_STORE_NODES` to the same value as `OC_EVENTS_ENDPOINT`. That way the cache uses the same nats instance as the event bus.
  -   When using the `nats-js-kv` store, it is possible to set `OC_CACHE_DISABLE_PERSISTENCE` to instruct nats to not persist cache data on disc.

## S3 customer-provided encryption keys (SSE-C)

For the `decomposeds3` driver (also exposed as the legacy `s3ng` alias), set an
optional encryption key beside the bucket declaration:

```yaml
storage_users:
  driver: decomposeds3
  drivers:
    decomposeds3:
      endpoint: https://s3.example.com
      region: us-east-1
      bucket: files
      access_key: <access-key>
      secret_key: <secret-key>
      sse_c_key: <base64-encoded-32-byte-key>
```

The equivalent environment variable is `STORAGE_USERS_DECOMPOSEDS3_SSE_C_KEY`.
Generate a random key with `openssl rand -base64 32` and store it as a secret.
An empty key preserves existing behavior. A configured key enables SSE-C for
uploads, including multipart uploads, and is supplied when reading blobs and
their metadata. The blobstore maintenance commands use the same setting.
HTTPS is required, and the S3 service must allow SSE-C uploads.

Back up and retain the encryption key: it is required to read objects and file
versions encrypted with it. Changing the setting does not re-encrypt existing
objects. Migration and key rotation must be handled separately before changing
the key or enabling SSE-C on an existing bucket. Missing or incorrect keys cause
reads to fail; OpenCloud does not retry without encryption.

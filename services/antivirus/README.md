# Antivirus

The `antivirus` service is responsible for scanning files for viruses.

## Memory Considerations

The antivirus service can consume considerable amounts of memory.
This is relevant to provide or define sufficient memory for the deployment selected.
To avoid out of memory (OOM) situations, the following equation gives a rough overview based on experiences made.
The memory calculation comes without any guarantee, is intended as overview only and subject of change.

`memory limit` = `max file size` x `workers` x `factor 8 - 14`

With:
`ANTIVIRUS_WORKERS` == 1
```plaintext
 50MB file --> factor 14   --> 700MB memory
844MB file --> factor  8,3 -->   7GB memory
```

## Configuration

### Antivirus Scanner Type

The antivirus service currently supports [ICAP](https://tools.ietf.org/html/rfc3507) and [ClamAV](http://www.clamav.net/index.html) as antivirus scanners.
The `ANTIVIRUS_SCANNER_TYPE` environment variable is used to select the scanner.
The detailed configuration for each scanner heavily depends on the scanner type selected.
See the environment variables for more details.

  -   For `icap`, only scanners using the `X-Infection-Found` header are currently supported.
  -   For `clamav` only local sockets can currently be configured.

### Maximum Scan Size

Several factors can make it necessary to limit the maximum filesize the antivirus service uses for scanning.
Use the `ANTIVIRUS_MAX_SCAN_SIZE` environment variable to scan only a given number of bytes,
or to skip the whole resource.

Even if it is recommended to scan the whole file, several factors like scanner type and version,
bandwidth, performance issues, etc. might make a limit necessary.

In such cases, the antivirus max scan size mode can be handy, the following modes are available:

  -   `partial`: The file is scanned up to the given size. The rest of the file is not scanned. This is the default mode `ANTIVIRUS_MAX_SCAN_SIZE_MODE=partial`
  -   `skip`: The file is skipped and not scanned. `ANTIVIRUS_MAX_SCAN_SIZE_MODE=skip`

**IMPORTANT**
> Streaming of files to the virus scan service still [needs to be implemented](https://github.com/owncloud/ocis/issues/6803).
> To prevent OOM errors `ANTIVIRUS_MAX_SCAN_SIZE` needs to be set lower than available ram and or the maximum file size that can be scanned by the virus scanner.

### Antivirus Workers

The number of concurrent scans can be increased by setting `ANTIVIRUS_WORKERS`. Be aware that this will also increase memory usage.

### Scan Priority

A user who uploads thousands of files must not hold back a colleague who saves a
single document. The antivirus service therefore queues the scans in two lanes,
and its workers take a scan from the low-priority lane when the high-priority
lane is empty. While both lanes have scans waiting, every tenth scan the workers
that take low-priority scans start is a low-priority one.

Every user can have `ANTIVIRUS_PRIORITY_MAX_OUTSTANDING_JOBS` scans (10 by
default) queued or running in the high-priority lane. The further scans of the
user wait in the low-priority lane, so a bulk upload holds back the scans of the
other users by at most these few scans. As soon as some of them are finished,
the next scans of the user use the high-priority lane again, also when older
scans of the user still wait in the low-priority lane. Keep the value at most
`ANTIVIRUS_WORKERS`, so that a single bulk upload can't hold back the other
users for more than one scan per worker.

Scans that read more data than `ANTIVIRUS_PRIORITY_LARGE_FILE_SIZE` (100MB by
default) always wait in the low-priority lane, also the only file of a user. The
data a scan reads is limited by `ANTIVIRUS_MAX_SCAN_SIZE`, so with the default
settings no scan is that large. The setting takes effect when
`ANTIVIRUS_MAX_SCAN_SIZE` is raised or set to 0, set it to 0 as well to scan
large files in the high-priority lane.

The scans in the low-priority lane are done in the order in which they were
queued, a retried scan goes back to its place in that order. While other users
keep the high-priority lane busy, the low-priority lane gets every tenth scan the
workers that take low-priority scans start, so bulk uploads are scanned more
slowly, but they are scanned. A queued scan stays in the queue until it is done,
it doesn't expire. A running scan is not interrupted.

`ANTIVIRUS_HIGH_PRIORITY_RESERVED_WORKERS` workers (1 by default) never take a
scan from the low-priority lane, so a high-priority scan doesn't wait for a long
running bulk scan. They stay idle while only low-priority scans are queued, set
the value to 0 to use all workers for them. At least one worker always takes
low-priority scans.

Set `ANTIVIRUS_PRIORITY_ENABLED=false` to scan the files in the order in which
their scans were queued.

The queue is the `antivirus-queue` stream in NATS JetStream, shared by all
instances of the antivirus service. With several instances, a user can get a few
more scans into the high-priority lane than configured. Set
`ANTIVIRUS_QUEUE_REPLICAS` to 3 in a clustered NATS. If the stream or its
consumers are deleted, e.g. because NATS lost its JetStream state, the service
stops with an error and creates them again when it is restarted, resume the
scans that waited in the stream with
`opencloud postprocessing resume -s virusscan`. The metrics
`opencloud_antivirus_scans_queued_total`, `opencloud_antivirus_scans_waiting`
and `opencloud_antivirus_scan_wait_seconds` show the scans per lane.

The service reads the scan requests from `main-queue` with the `antivirus-pull`
consumer. If it is deleted, the service stops with an error and creates it
again when it is restarted. The new consumer starts 30 minutes before the last
scan the service queued, or with the oldest event in `main-queue` if it never queued
a scan, so the requests published in between are scanned, and a few others can
be scanned a second time.

The NATS user of the service needs the permissions to read the info of the
`main-queue` and `antivirus-queue` streams and of their consumers, to create and
update both streams (the service sets the MaxAge of `main-queue` if it has
none), to create the consumers of both streams and to delete the `antivirus`
consumer of `main-queue`, to pull messages from the consumers
(`$JS.API.CONSUMER.MSG.NEXT.>`), to acknowledge messages (`$JS.ACK.>`), and to
publish to `main-queue` and `antivirus.queue.>`.

Earlier versions read the scan requests with the `antivirus` consumer, the new
version uses the `antivirus-pull` consumer. When it creates it, it starts after
the scan requests the `antivirus` consumer acknowledged, so the scan requests
that were waiting for an earlier version are scanned too. Earlier versions
acknowledged a scan request when they took it from NATS, before a worker was
free to scan it. Up to one such request per instance of an earlier version, and
the scans that were cut off when the instances were stopped, stay in
postprocessing, resume them with `opencloud postprocessing resume -s virusscan`
after the upgrade.

Then the service deletes the `antivirus` consumer, and instances of an earlier
version that still run during an upgrade stop receiving scan requests. They
still scan the requests they received already, up to about 1000, so the files
these instances took during the upgrade can be scanned a second time. If the
consumer can't be deleted, e.g. because the NATS user may not delete consumers,
the service doesn't start, delete it with
`nats consumer rm main-queue antivirus`. An instance of an earlier version that
is started after the upgrade creates the `antivirus` consumer again, and every
file is scanned a second time while it runs.

After a downgrade, the scans still waiting in the queue and the uploads between
stopping this version and starting the earlier one stay in postprocessing until
the service is upgraded again, or until they are resumed with
`opencloud postprocessing resume -s virusscan`. When the service is upgraded
again, it scans the waiting scans, and it continues with its `antivirus-pull`
consumer, so it scans these uploads, and the files the earlier version scanned
in the meantime a second time. That only holds for the requests of the last 7
days: `main-queue` keeps events for 7 days (its MaxAge), so after a downgrade of
more than 7 days, the uploads of older requests stay in postprocessing, resume
them with `opencloud postprocessing resume -s virusscan` after the upgrade.
Postprocessing ignores the second outcome of an upload that the storage
has finished already, successfully or not.

### Infected File Handling

The antivirus service allows three different ways of handling infected files. Those can be set via the `ANTIVIRUS_INFECTED_FILE_HANDLING` environment variable:

  -   `delete`: (default): Infected files will be deleted immediately, further postprocessing is cancelled.
  -   `abort`:  (advanced option): Infected files will be kept, further postprocessing is cancelled. Files can be manually retrieved and inspected by an admin. To identify the file for further investigation, the antivirus service logs the abort/infected state including the file ID. The file is located in the `storage/users/uploads` folder of the OpenCloud data directory and persists until it is manually deleted by the admin via the [Manage Unfinished Uploads](https://github.com/opencloud-eu/opencloud/tree/main/services/storage-users#manage-unfinished-uploads) command.
  -   `continue`:  (not recommended): Infected files will be marked via metadata as infected, but postprocessing continues normally. Note: Infected Files are moved to their final destination and therefore not prevented from download, which includes the risk of spreading viruses.

In all cases, a log entry is added declaring the infection and handling method and a notification via the `userlog` service sent.

### Scanner Inaccessibility

In case a scanner is not accessible by the antivirus service like a network outage, service outage or hardware outage, the antivirus service uses the `abort` case for further processing, independent of the actual setting made. In any case, an error is logged noting the inaccessibility of the scanner used.

## Operation Modes

The antivirus service can scan files during `postprocessing`. `on demand` scanning is currently not available and might be added in a future release.

### Postprocessing

The antivirus service will scan files during postprocessing. It listens for a postprocessing step called `virusscan`. This step can be added in the environment variable `POSTPROCESSING_STEPS`. Read the documentation of the [postprocessing service](https://github.com/opencloud-eu/opencloud/tree/main/services/postprocessing) for more details.

The number of concurrent scans can be increased by setting `ANTIVIRUS_WORKERS`, but be aware that this will also increase the memory usage.

### Scaling in Kubernetes

In kubernetes, `ANTIVIRUS_WORKERS` and `ANTIVIRUS_MAX_SCAN_SIZE` can be used to trigger the horizontal pod autoscaler by requesting a memory size that is below `ANTIVIRUS_MAX_SCAN_SIZE`. Keep in mind that `ANTIVIRUS_MAX_SCAN_SIZE` amount of memory might be held by `ANTIVIRUS_WORKERS` number of go routines.

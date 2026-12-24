# Search

The search service is responsible for metadata and content extraction,
the retrieved data is indexed and made searchable.

The search service runs out of the box with the shipped default `basic` configuration.
No further configuration is needed.

Note that as of now, the search service cannot be scaled.
Consider using dedicated hardware for this service in case more resources are needed.

## Search backends

To store and query the indexed data, a search backend is needed.

As of now, the search service supports the following backends:

- [bleve](https://github.com/blevesearch/bleve) (default)
- [opensearch](https://opensearch.org/)

### Bleve

Bleve is a lightweight, embedded full-text search engine written in Go and is the default search backend.
It is straightforward to set up and requires no additional services to run.

The following optional settings can be set:

*   `SEARCH_ENGINE_BLEVE_DATA_PATH=/path/to/bleve/index` (default: `$OC_BASE_DATA_PATH/search`): Path to store the bleve index.

#### Memory

Bleve stores the index in segments and merges smaller segments into larger ones in the background. A merge keeps the positions of each word across the whole new segment in memory, so it can briefly need much more memory than indexing or searching. How much depends on the size of the segments, and they grow with the index.

This mostly matters with content extraction and many large text files, such as books or long documents. As a rough guide, keep about a tenth of the index size (the size of the bleve directory in the data path) free in addition to what OpenCloud otherwise uses, and expect that to grow along with the index. Merges run whenever bleve decides to, not only during a reindex. If the search service is killed for running out of memory while or after indexing, give it more memory.

### OpenSearch

OpenSearch is a distributed, RESTful search and analytics engine capable of addressing a growing number of use cases.
Additionally, it provides advanced features like clustering, replication, and sharding.

To enable OpenSearch as a backend, the following settings must be set:

*   `SEARCH_ENGINE_TYPE=open-search`
*   `SEARCH_ENGINE_OPEN_SEARCH_CLIENT_ADDRESSES=http://YOUR-OPENSEARCH.URL:9200` (comma-separated list of OpenSearch addresses)

Additionally, the following optional settings can be set:

*   `SEARCH_ENGINE_OPEN_SEARCH_RESOURCE_INDEX_NAME=val` (default:
    `opencloud-resource`): base name of the OpenSearch index. The running
    index is suffixed with the current schema version; a breaking schema
    change targets a fresh index, the old one stays in place.
*   `SEARCH_ENGINE_OPEN_SEARCH_CLIENT_USERNAME=val`: Username for HTTP Basic Authentication.
*   `SEARCH_ENGINE_OPEN_SEARCH_CLIENT_PASSWORD=val`: Password for HTTP Basic Authentication.
*   `SEARCH_ENGINE_OPEN_SEARCH_CLIENT_HEADER=val`: HTTP headers to include in requests.
*   `SEARCH_ENGINE_OPEN_SEARCH_CLIENT_CA_CERT=val` CA certificate for TLS connections.
*   `SEARCH_ENGINE_OPEN_SEARCH_CLIENT_RETRY_ON_STATUS=val` HTTP status codes that trigger a retry.
*   `SEARCH_ENGINE_OPEN_SEARCH_CLIENT_DISABLE_RETRY=val` Disable retries on errors.
*   `SEARCH_ENGINE_OPEN_SEARCH_CLIENT_ENABLE_RETRY_ON_TIMEOUT=val`: Enable retries on timeout.
*   `SEARCH_ENGINE_OPEN_SEARCH_CLIENT_MAX_RETRIES=val`: Maximum number of retries for requests.
*   `SEARCH_ENGINE_OPEN_SEARCH_CLIENT_COMPRESS_REQUEST_BODY=val`: Compress request bodies.
*   `SEARCH_ENGINE_OPEN_SEARCH_CLIENT_DISCOVER_NODES_ON_START=val`: Discover nodes on service start.
*   `SEARCH_ENGINE_OPEN_SEARCH_CLIENT_DISCOVER_NODES_INTERVAL=val`: Interval for discovering nodes.
*   `SEARCH_ENGINE_OPEN_SEARCH_CLIENT_ENABLE_METRICS=val`: Enable metrics collection.
*   `SEARCH_ENGINE_OPEN_SEARCH_CLIENT_ENABLE_DEBUG_LOGGER=val`: Enable debug logging.
*   `SEARCH_ENGINE_OPEN_SEARCH_CLIENT_INSECURE=val`: Skip TLS certificate verification.

### Bringing an existing index over

A version that changes how resources are indexed works on a new index and leaves the old one untouched.
The new index starts empty and has to be filled, see [MIGRATION.md](MIGRATION.md). New installations are
not affected.

## Query language

By default, [KQL](https://learn.microsoft.com/en-us/sharepoint/dev/general-development/keyword-query-language-kql-syntax-reference) is used as the query language.
For an overview of how to write kql queries, please read the [microsoft documentation](https://learn.microsoft.com/en-us/sharepoint/dev/general-development/keyword-query-language-kql-syntax-reference).

Not all parts are supported, the following list gives an overview of parts that are not implemented yet:

*   Synonym operators
*   Inclusion and exclusion operators
*   Dynamic ranking operator
*   ONEAR operator
*   NEAR operator
*   Date intervals

In [this ADR](https://github.com/owncloud/ocis/blob/docs/ocis/adr/0020-file-search-query-language.md) you can read why KQL was chosen.

### Operators

`NOT` binds tighter than `AND`, and `AND` binds tighter than `OR`, as the [KQL specification](https://learn.microsoft.com/en-us/openspecs/sharepoint_protocols/ms-kql/1f43c625-120a-4b0f-8971-fd499bb0e8a9) ranks them. Parentheses change that.

| Query | Reads as |
|---|---|
| `tag:a AND tag:b OR tag:c` | `(tag:a AND tag:b) OR tag:c` |
| `tag:a OR tag:b AND tag:c` | `tag:a OR (tag:b AND tag:c)` |
| `tag:a OR NOT tag:b` | `tag:a OR (NOT tag:b)` |

Restrictions without an operator between them all have to match, except for those on the same property, which are alternatives. An explicit `AND` or `OR` binds tighter than that.

| Query | Reads as |
|---|---|
| `tag:a name:x` | `tag:a AND name:x` |
| `tag:a tag:b name:x` | `(tag:a OR tag:b) AND name:x` |
| `tag:a name:x tag:b` | `(tag:a OR tag:b) AND name:x` |
| `tag:a tag:b AND name:x` | `tag:a AND tag:b AND name:x` |

### Values

A value has to fit the type of its property. Otherwise the search answers with a bad request that names the property and what it takes.

| Property holds | Takes | Bad request |
|---|---|---|
| a number, as `size` | a number: `size:50`, `size>=50` | `size:big`, `size:>50`, `size:50..500`, `size:2022-03-15` |
| a date, as `mtime` | a date, a date and time or a keyword: `mtime:2022-03-15`, `mtime>=2022-03-15T12:00:00Z`, `mtime:today` | `mtime:soon`, `mtime:5`, `mtime:(2022-03-15 OR 2022-03-16)` |
| a yes or no, as `hidden` | `true`, `false`, `yes`, `no`, `1` and `0`, in any case. The beginning of a word counts for it: `hidden:t` | `hidden:maybe`, `hidden>5` |
| text, as `name` | any text, a date and `true` included: `name:2022-03-15`, `content:today` | a comparison: `name>5` |

`type` takes `file`, `folder` or a number. A property the index does not know takes any value and matches nothing.

### KQL Extensions

OpenCloud extends KQL with predicates that are not part of Microsoft's
[KQL](https://learn.microsoft.com/en-us/sharepoint/dev/general-development/keyword-query-language-kql-syntax-reference) specification.

#### Geo queries

KQL defines no geo operations; SharePoint only offers distance-based
[result ranking via sort formulas](https://learn.microsoft.com/en-us/sharepoint/dev/general-development/sorting-search-results-in-sharepoint#examples).
OpenCloud supports filtering on geopoint fields (currently `location`) with geo predicates:

*   `location:geo.distance(lat, lon, radius)` within `radius` of a point (units `km`, `m`, `mi`), e.g. `location:geo.distance(48.2, 16.3, 5km)`
*   `location:geo.bbox(minLat, minLon, maxLat, maxLon)` inside a bounding box
*   `location:geo.polygon(lat lon, lat lon, ...)` inside a polygon (at least three vertices)

Like other values, predicates can share the field of a group: `location:(geo.distance(48.2, 16.3, 5km) OR geo.distance(52.5, 13.4, 5km))`.

Latitudes outside -90..90, longitudes outside -180..180, a radius that is not greater than zero, a box without area and a polygon with fewer than three distinct points or a repeated point are rejected as a bad request.

### Quoting values

Put a value in double quotes when it contains a space, a parenthesis or a double quote, or when it should not be read as an operator such as `AND`, `OR` or `NOT`: `name:"quarterly report"`, `tag:"draft (old)"`, `name:"rock AND roll"`.

Inside the quotes only the double quote is special. Write it twice to search for one double quote, as the [KQL specification](https://learn.microsoft.com/en-us/openspecs/sharepoint_protocols/ms-kql/56ed4d93-d021-430b-a367-972122d00111) defines it:

```
name:"*""draft""*"
```

finds `Offer "draft" v2.pdf`. Every other character stands for itself, the backslash and the slash included:

| Character | In a quoted value | In an unquoted value |
|---|---|---|
| `"` | write it twice: `""` | not allowed, the query is rejected |
| `\` | itself: `content:"C:\temp\new"` | itself: `name:back\slash.txt` |
| `/` | itself: `tag:"a/b"` | itself: `mediatype:image/png` |
| space, `(`, `)` | itself | can't be part of the value |
| `*` | matches any number of characters | matches any number of characters |
| `?` | matches exactly one character | matches exactly one character |

A backslash does not escape anything. `name:"*\"draft\"*"` does not look for a quoted `draft`, it is `name:"*\"` followed by `draft\` and `"*"`.

`*` and `?` are always wildcards, there is no way to search for a literal `*` or `?`.

To build a query from user input, replace every `"` in the input with `""` and put the result in double quotes, for example `name:"*` + input + `*"`. Nothing else needs escaping.

The quotes only decide what the value is. Whether a character takes part in the match depends on the field: `content` and the words of `name` and `title` are matched by their words, so `content:"""draft"""` finds the same documents as `content:"draft"`, while a wildcard on `name` or a tag compares the whole value including its quotes.

## Query template

`SEARCH_QUERY_TEMPLATE` is a KQL template every search runs through. Default:

```
({{.QUERY}}) AND (NOT path:"./.space" AND NOT id:{{.SPACE_ROOT_PERSONAL}})
```

*   `({{.QUERY}})` the user's search. Keep the parentheses.
*   `{{.SPACE_ROOT_PERSONAL}}` / `{{.SPACE_ROOT_PROJECT}}` become the current space root, else a non-matching id.

Empty turns it off. The service checks the template at startup, the [values](#values) of its restrictions included.

## Paging and counts

Matches are ordered by score, matches of the same score by their id. Pages are therefore stable as long as the index does not change. Between two requests a write can change scores and shift offsets, so a match can show up on two pages or on none. On OpenSearch every search of a user goes to the same shard copies, because replicas may score a document differently.

How deep a search pages depends on the engine. Bleve has no limit. OpenSearch answers up to `index.max_result_window` matches of a space, 10000 by default, and rejects an offset and page size that reach beyond it as a bad request. The setting can be raised on the index, at the cost of memory per request on the OpenSearch nodes.

The total and the aggregation buckets count a resource once per way it reaches the user. A file in a folder that was shared twice with the user, or in a project space the user is a member of and also received a share from, is counted once per share or space and listed as often. A search with a `scope`, or with the `driveId` of a received share joined to the whole query with AND, looks at one place, so it counts and lists a resource once: the space for a member of it, otherwise the innermost share around the scope. Next to an `OR` or behind a `NOT`, the `driveId` of a received share stands for the files of that share and does not narrow the search to it.

## Content analysis / Extraction

The search service supports the following content extraction methods:

*   `Basic`: enabled by default, only provides metadata extraction.
*   `Tika`: needs to be installed and configured separately, provides content extraction for many file types.

Note that the file content has to be transferred to the search service internally for content extraction,
which is resource-intensive and can lead to delays with larger documents.

### Basic

This extractor is the simplest one and just uses the resource information provided by OpenCloud.
It does not do any further content analysis.

### Tika

The main difference is that this extractor is able to analyze and extract data from more advanced file types like PDF, DOCX, PPTX, etc.
However, [Apache Tika](https://tika.apache.org/) is required for this task.
Read the [Getting Started with Apache Tika](https://tika.apache.org/) guide on how to install and run Tika or use a ready to run [Tika container](https://hub.docker.com/r/apache/tika).
See the [Tika container usage document](https://github.com/apache/tika-docker#usage) for a quickstart.

As soon as Tika is installed and configured, the search service needs to be told to use it.

The following settings must be set:

*   `SEARCH_EXTRACTOR_TYPE=tika`
*   `SEARCH_EXTRACTOR_TIKA_TIKA_URL=http://YOUR-TIKA.URL` (or the shared `OC_TIKA_URL`, which the webdav service reads for thumbnails too)

Additionally, the following optional settings can be set:

*   `SEARCH_EXTRACTOR_TIKA_CLEAN_STOP_WORDS=true` (default: `true`): ignore stop words like `I`, `you`, `the` during content extraction.
*   `SEARCH_CONTENT_EXTRACTION_SIZE_LIMIT=20971520` (default: 20 MiB): files up to this size get their content extracted. Of a larger file only the metadata is extracted, such as EXIF or the image size, from its first bytes up to this size.
*   `SEARCH_EXTRACTOR_TIKA_TIMEOUT=5m` (default: `5m`): the time one extraction may take, from downloading the file to the answer of Tika. A longer one counts as a failure of the file, see below. Raise it if OCR of large files takes longer, `0` disables the limit.
*   `SEARCH_CONTENT_EXTRACTION_TEXT_LIMIT=16777216` (default: 16 MiB): only the first this many bytes of the text Tika extracts from a file are indexed, the rest is not searchable. Indexing needs many times the size of the text in memory, and a file Tika takes for text when it is not, such as an unknown binary format, can turn into far more text than the file size suggests. `0` indexes all of it.

#### Files Tika Cannot Parse

A file Tika cannot parse, such as a broken PDF or an image the OCR fails on, is still indexed by name, path and tags, so it stays findable. The same goes for a file the storage refuses to hand out, for example one deleted meanwhile, and for a file whose extraction takes longer than `SEARCH_EXTRACTOR_TIKA_TIMEOUT` while Tika still answers a request for its version. The content is tried again on the first reindex of its space at least one hour after the failure, and on the first one at least one day after that. After the third failure the service logs a warning with the path and stops trying until the file changes. If Tika or the file is unreachable (a failed connection, a server error, too many requests or a Tika that does not answer its version within five seconds), a space reindex retries the extraction up to five times, one second apart, so a restarting Tika does not leave gaps. Once Tika was unreachable, the reindex asks Tika for its version before each extraction and skips the extraction while it gets no answer. A file still unreachable after that is indexed by name as well, this does not count as a failure and every later reindex tries again. After five such files in a row the reindex assumes Tika is down: it indexes the remaining files by name without retries until an extraction succeeds again, and reports an error naming the number of files indexed by name only once the space is done.

To list the files the service gave up on, search for:

```text
extractionfailure.count>=3
```

A reindex with `--force-rescan` (see below) tries these files again regardless of the limit, for example after a Tika upgrade.

## Manually Trigger Re-Indexing a Space

The service includes a command-line interface to trigger re-indexing a space:

```shell
opencloud search index --space $SPACE_ID
```

It can also be used to re-index all spaces:

```shell
opencloud search index --all-spaces
```

Please note that a reindex only picks up new or changed files. Files that have already been indexed are not scanned again, even if the configuration or the whole extractor has been changed. To force a full rescan (re-running the extractor on every file) you need to use the `force-rescan` flag:


```shell
opencloud search index --all-spaces --force-rescan
```

The command connects to the service's gRPC address (`SEARCH_GRPC_ADDR`) unless `--endpoint` is given, with the TLS mode set in `OC_GRPC_CLIENT_TLS_MODE`. With `on`, the server certificate is verified against that address, so if `SEARCH_GRPC_ADDR` is a bind address such as `0.0.0.0:9220`, pass `--endpoint` with a host name the certificate is valid for.

## Optimizing the Index

Every write adds segments to the Bleve index, which the service merges in the background. After a large reindex, many segments can remain, and each search has to read all of them. The `optimize` command merges them into one without indexing anything again:

```shell
opencloud search optimize
```

The index stays searchable and writable while it is optimized. The command returns once the merge is done. Pressing Ctrl+C stops the merge. If a background merge is running at that moment, the service finishes it first, a new `optimize` is refused until then. A merge that fails, for example because the disk is full, is retried by Bleve until it succeeds, so the command does not return; Ctrl+C ends it. It takes the same `--endpoint` and `--insecure` flags as `index`.

The command applies to Bleve only. OpenSearch merges its segments according to the merge policy of the cluster, so the command reports it as not supported there.

## Metrics

The search service exposes the following prometheus metrics at `<debug_endpoint>/metrics` (as configured using the `SEARCH_DEBUG_ADDR` env var):

| Metric Name | Type | Description | Labels |
| --- | --- | --- | --- |
| `opencloud_search_build_info` | Gauge | Build information | `version` |
| `opencloud_search_events_outstanding_acks` | Gauge | Number of outstanding acks for events | |
| `opencloud_search_events_unprocessed` | Gauge | Number of unprocessed events | |
| `opencloud_search_events_redelivered` | Gauge | Number of redelivered events | |
| `opencloud_search_search_duration_seconds` | Histogram | Duration of search operations in seconds | `status` |
| `opencloud_search_index_duration_seconds` | Histogram | Duration of indexing operations in seconds | `status` |
| `opencloud_search_engine_panics_total` | Counter | Number of panics recovered from the search engine, the index may be stale afterwards | `op` |
| `opencloud_search_bleve_async_errors_total` | Counter | Number of errors reported by the background goroutines of the bleve index | `source`, `err_type` |

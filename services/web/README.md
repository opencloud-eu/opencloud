# Web

The web service embeds and serves the static files for the [OpenCloud Web Client](https://github.com/opencloud-eu/web).
Note that clients will respond with a connection error if the web service is not available.

The web service also provides a minimal API for branding functionality like changing the logo shown.

## Custom Compiled Web Assets

If you want to use your custom compiled web client assets instead of the embedded ones,
then you can do that by setting the `WEB_ASSET_CORE_PATH` variable to point to your compiled files.
See [OpenCloud Web / Getting Started](https://docs.opencloud.eu/clients/web/getting-started/) for more details.

## Web UI Configuration

*   Single configuration settings of the embedded web UI can be defined via `WEB_OPTION_xxx` environment variables.
*   A json based configuration file can be used via the `WEB_UI_CONFIG_FILE` environment variable.
*   If a json based configuration file is used, these configurations take precedence over single options set.

### Web UI Options

Besides theming, the behavior of the web UI can be configured via options. See the environment variables `WEB_OPTION_xxx`
for more details.

### Web UI Config File

When defined via the `WEB_UI_CONFIG_FILE` environment variable, the configuration of the web UI can be made
with a [json based](https://github.com/opencloud-eu/web/tree/master/config) file.

### Embedding Web

Web can be consumed by another application in a stripped down version called “Embed mode”.
This mode is supposed to be used in the context of selecting or sharing resources.

For more details see the developer documentation [OpenCloud Web / Embed Mode](https://docs.opencloud.eu/docs/dev/web/embed-mode).
See the environment variables: `WEB_OPTION_MODE` and `WEB_OPTION_EMBED_TARGET` to configure the embedded mode.

## Web Apps

The administrator of the environment is capable of providing custom web applications to the users.
This feature is useful for organizations that want to provide third party or custom apps to their users.

It's important to note that the feature at the moment is only capable of providing static (js, mjs, e.g.) web applications
and does not support injection of dynamic web applications (custom dynamic backends).

### Loading Themes

Web themes are loaded, if added in the OpenCloud source code, at build-time from
`<opencloud_repo>/services/web/assets/themes`.
This cannot be manipulated at runtime.

Additionally, the administrator can provide custom themes by storing it in the path defined by the environment
variable `WEB_ASSET_THEMES_PATH`.

With the theme root directory defined, the system needs to know which theme to use.
This can be done by setting the `WEB_UI_THEME_PATH` environment variable.

The final theme is composed of the built-in and the custom theme provided by the
administrator via `WEB_ASSET_THEMES_PATH` and `WEB_UI_THEME_PATH`.

For example, OpenCloud by default contains a built-in OpenCloud theme.
If the administrator provides a custom theme via the `WEB_ASSET_THEMES_PATH` directory like,
`WEB_ASSET_THEMES_PATH/opencloud/themes.json`, this one will be used instead of the built-in one.

Some theme keys are mandatory, like the `common.shareRoles` settings.
Such mandatory keys are injected automatically at runtime if not provided.

### Loading Applications

Web applications are loaded, if added in the OpenCloud source code, at build-time from
`<opencloud_repo>/services/web/assets/apps`. This cannot be manipulated at runtime.

Additionally, the administrator can provide custom applications by storing them in the path defined by the environment
variable `WEB_ASSET_APPS_PATH`.

This environment variable defaults to the OpenCloud base data directory `$OC_BASE_DATA_PATH/web/assets/apps`,
but can be redefined with any path set manually.

The final list of available applications is composed of the built-in and the custom applications provided by the
administrator via `WEB_ASSET_APPS_PATH`.

For example, if OpenCloud contains a built-in extension named `image-viewer-dfx` and the administrator provides a custom application named `image-viewer-obj` via the `WEB_ASSET_APPS_PATH` directory, the user will be able to access both
applications from the WebUI.

### Application Structure

* Applications always have to follow a strict structure.\
Everything else is skipped and not considered as an application.
   *   Each application must be in its own directory accessed via `WEB_ASSET_APPS_PATH`.
   *   Each application directory must contain a `manifest.json` file.
   *   Each application directory can contain a `config.json` file.

* The `manifest.json` file contains the following fields:
   *   `entrypoint` - required\
       The entrypoint of the application like `index.js`, the path is relative to the parent directory.
   *   `config` - optional\
       A list of key-value pairs that are passed to the global web application configuration `apps.yaml`.

### Application Configuration

If a custom configuration is needed, the administrator must provide the required configuration inside the `$OC_BASE_DATA_PATH/config/apps.yaml` file.

NOTE: An application manifest should _never_ be changed manually, see [Using Custom Assets](#using-custom-assets) for customisation.

The `apps.yaml` file must contain a list of key-value pairs which gets merged with the `config` field. For example, if the `image-viewer-obj` application contains the following configuration:

```json
{
  "entrypoint": "index.js",
  "config": {
    "maxWidth": 1280,
    "maxHeight": 1280
  }
}
```

The `apps.yaml` file contains the following configuration:

```yaml
image-viewer-obj:
  config:
    maxHeight: 640
    maxSize: 512
```

optional each application can have its own configuration file, which will be loaded by the WEB service.

```json
{
  "config": {
    "maxWidth": 320
  }
}
```

The Merge order is as follows: local.config overwrites > global.config overwrites > manifest.config.
The result will be:

```json
{
  "external_apps": [
    {
      "id": "image-viewer-obj",
      "path": "index.js",
      "config": {
        "maxWidth": 320,
        "maxHeight": 640,
        "maxSize": 512
      }
    }
  ]
}
```

Besides the configuration from the `manifest.json` file,
the `apps.yaml` or the `config.json` file can also contain the following fields:

*   `disabled` - optional\
    Defaults to `false`. If set to `true`, the application will not be loaded.

### Using Custom Assets

Besides the configuration and application registration, in the process of loading the application assets, the system uses a mechanism to load custom assets.

This is useful for cases where just a single asset should be overwritten, like a logo or similar.

Consider the following: OpenCloud is shipped with a default web app named `image-viewer-dfx` which contains a logo,
but the administrator wants to provide a custom logo for that application.

This can be achieved using the path defined via `WEB_ASSET_APPS_PATH` and adding a custom structure like `WEB_ASSET_APPS_PATH/image-viewer-dfx/`. Here you can add all custom assets to load like `logo.png`. On loading the web app, custom assets defined overwrite default ones.

This also applies for the `manifest.json` file, if the administrator wants to provide a custom one.

### Symlinks in the Asset Directories

The web service only serves files from inside the asset directories (`WEB_ASSET_CORE_PATH`, `WEB_ASSET_APPS_PATH` and `WEB_ASSET_THEMES_PATH`), and the logo upload only writes there:

*   A relative symlink that stays inside the directory works, also chains of them, like the ones of a Kubernetes ConfigMap or Secret mounted as a volume (`theme.json -> ..data/theme.json`), and symlinked directories inside it.
*   The configured path itself may be a symlink, e.g. `WEB_ASSET_THEMES_PATH=/etc/opencloud/themes` with `themes -> /srv/themes`.
*   A symlink that leads out of the directory, e.g. `WEB_ASSET_APPS_PATH/myapp -> /opt/opencloud-apps/myapp`, is not followed: the file is treated as missing, so the built-in file is used if there is one. An application installed that way is no longer listed.
*   An absolute symlink is not followed either, even if it points inside the directory, e.g. `theme.json -> /var/lib/opencloud/web/assets/themes/opencloud/theme.json`. Use a relative one instead: `theme.json -> opencloud/theme.json`.

The web service logs each such path once at the `warn` level, with the message "a symlink leads out of the directory or is absolute, the file is treated as missing".

To provide files that are stored somewhere else, mount them into the asset directory (a bind mount, a Docker volume or a Kubernetes volume) or copy them there. Mount points inside the directory work like any other directory.

A missing asset directory is fine: the built-in assets are used, and the logo upload creates the themes directory. If a configured path can't be used as a directory, e.g. because it is a file or not readable, the web service doesn't start.

## Updating Web Clients

The web client loads `config.json` and its theme once, when the page loads. The web service tells web clients about changes with a `client-reload` event, which goes through the event bus to the `sse` service and from there to every open SSE connection (see the `sse` service). The event is `events.BroadcastSSE` of reva; its message is JSON:

```json
{"id": "<uuid>", "mode": "page", "force": true, "countdown": 120, "spread": 300, "announcement": null}
```

| Mode | Sent when | The web client |
|---|---|---|
| `announcement` | The announcement is saved (`PUT /announcement`) | Shows `announcement` from the event, or removes the banner for `null`. No request. |
| `theme` | A logo is uploaded or reset (`/branding/logo`) | Loads `theme.json` again and applies it. |
| `config` | The service starts with changed options | Loads `config.json` again and applies it. |
| `page` | The service starts with changed apps, theme, OIDC settings, scripts, styles, translations or a new web client build | Asks the user to reload. With `force`, it reloads after `countdown` seconds, but waits for running uploads. |

`spread` is the longest time in seconds a client waits at random before it acts, so that not all clients do it at once.

`page` events of the check at startup also carry `fingerprint`: the `Page` part of the fingerprint they announce (see below). Every `config.json` has the same value of the running web service in the header `X-Web-Fingerprint`. A web client keeps the value of the first `config.json` it loads with the page and ignores `page` events with that value: it was loaded after the change and already has that state. Events from `opencloud web reload-clients` have no fingerprint, so every client acts on them.
 The clients also load `config.json` again when their SSE connection opens, the first time and after it was lost, to catch up on events they missed. The first check sends the `ETag` of the `config.json` the page was loaded with, so it usually gets a `304`. Every check compares the header `X-Web-Fingerprint` with the value the page was loaded with and asks the user to reload when it differs, also for a new version with an unchanged `config.json`. Clients without an SSE connection check `config.json` on focus (at most once a minute) and every five minutes. `config.json` has a weak `ETag`, so these checks usually get a `304` without a body.

### Changes at Startup

At startup, the web service computes a fingerprint of the rendered configuration (without the announcement) and of the version: a hash of the parts the client only applies when the page loads, plus the `index.html` of the core assets, which references the bundle by hashed file names, and a hash of the options. It keeps the fingerprint of the configuration the clients were last told about in its NATS key-value store (`WEB_STORE_*`), under `client-reload.announced`.

The first start with the feature only stores the fingerprint.

#### Several Replicas

Every replica keeps its own entry under `client-reload.replicas.<id>`. The `<id>` is the host name of the replica, in Kubernetes the name of the pod, with characters other than letters, digits, `-` and `_` replaced by `-`, plus a random suffix that is new for every start of the process, e.g. `opencloud-api-7f9c6d-x2kqp-4b3e8f02`. The entry holds the fingerprint, the host name and the start time, e.g. `{"fingerprint": {"page": "…", "config": "…"}, "host": "opencloud-api-7f9c6d-x2kqp", "started": "2026-12-15T09:30:00Z"}`; the replicas only compare the fingerprint. At its start, a replica logs its key and fingerprint with the message "registered the web configuration of this replica". A watch on these keys keeps the entries of all replicas in memory. After `WEB_CLIENT_RELOAD_DELAY`, each replica checks every 10 seconds:

1. Do all replicas with a fresh entry use its fingerprint? If not, it does nothing.
2. Does its fingerprint differ from `client-reload.announced`? Then it updates `client-reload.announced` with a revision check. Only the replica whose update succeeds sends the event, so it is sent once. If sending fails, it puts the previous fingerprint back, so that the next check finds the change again and retries.

During a rolling update, old and new replicas run side by side, so the event is sent after the update. Clients then can't load the old configuration from an old replica. A rollback is reported like any other change.

The entries are a sign of life, not a report of changes: the configuration of a replica doesn't change while it runs. Every replica rewrites its entry every 10 seconds and deletes it when it shuts down cleanly. A replica that stops without cleaning up, e.g. after a crash, an out-of-memory kill or a failed node, leaves its entry behind. An entry that hasn't been rewritten for 30 seconds, by the time the NATS server stored it, counts as stale: the check ignores it and deletes it, unless it was rewritten in the meantime. Without the renewal, an entry of a dead replica with an old configuration would block every later event. The age is the difference to the time of the replica's own entry, which it rewrites right before every check: both times come from the NATS server, so no local clock is involved. If a stale entry can't be deleted, e.g. because its replica rewrote it after all, the replica doesn't count on agreement until the next check.

#### Timing

| Case | When the event is sent |
|---|---|
| One replica starts with a changed configuration | `WEB_CLIENT_RELOAD_DELAY` after its start, plus up to 10 seconds |
| Rolling update, the old replicas shut down cleanly | Up to 10 seconds after the last old replica is gone, but not before `WEB_CLIENT_RELOAD_DELAY` after the start of the new replica |
| Rolling update, an old replica crashed | About 20 to 40 seconds after the crash: its entry is stale 30 seconds after its last renewal, and the next check comes up to 10 seconds later |
| Replicas with different configurations keep running, e.g. a stuck old pod | Not at all, until it is gone |
| A replica starts with the same configuration, e.g. when scaling out | Never |

The 10 seconds between renewals and checks and the 30 seconds until an entry is stale are constants in the code, not settings. The check also waits for the connection to the event bus, see below.

#### Leftovers in the Store

Every clean shutdown leaves a delete marker for the key of the replica, and a bucket without expiry would keep them forever. At its start, every replica removes the delete markers of replica keys that are older than an hour, key by key. Other keys of the bucket are left alone.

#### Why Not Simpler

A time-to-live per key would remove the entries of dead replicas by itself, but it needs NATS 2.11 or newer and a bucket created with that option. The service registry is not shared between processes when it runs in memory (`MICRO_REGISTRY=memory`), and the Kubernetes API isn't available outside Kubernetes. The NATS key-value store is available in every deployment that runs the web service.

`WEB_CLIENT_RELOAD_ON_CHANGE=false` switches the check at startup off. Events for the announcement and the logo are sent anyway.

### Spread

The spread comes from `WEB_CLIENT_RELOAD_CONFIG_SPREAD` (for `config` and `theme`) and `WEB_CLIENT_RELOAD_PAGE_SPREAD` (for `page`). With `WEB_CLIENT_RELOAD_DYNAMIC_SPREAD=true`, the web service asks the `sse` replicas for their number of open connections right before it sends an event and uses `connections ÷ WEB_CLIENT_RELOAD_CONFIG_RATE` (or `WEB_CLIENT_RELOAD_PAGE_RATE`) seconds, at least the fixed spread and at most `WEB_CLIENT_RELOAD_MAX_SPREAD`. If no `sse` replica answers within a second, the fixed spread applies. `WEB_CLIENT_RELOAD_MAX_SPREAD` of `0` or above 24 hours means 30 minutes, and no event has a spread above 24 hours. Answers with a negative or implausibly high count are ignored.

As a rule of thumb, the spread should be the number of web clients divided by the number of requests per second the installation can handle: `config.json` requests for `config` and `theme`, complete page loads for `page`. After a new version, each client also downloads the web client again, about 2.5 MB. For example, 10,000 clients at 50 page loads per second need a page spread of 200 seconds, and the new version then needs about 125 MB/s.

### Event Bus and Trust

The web service connects to the event bus with the `OC_EVENTS_*` settings, in the background, so that it serves the web client meanwhile. Connecting retries for up to 15 minutes. Until then, the announcement and logo handlers log that they couldn't tell the clients, and the check at startup waits. If the connection fails for good, the web service logs an error and sends no events until it is restarted.

The events carry no user data, and a disabled announcement is never sent. Anyone with access to the event bus or to the NATS key-value store of the web service can send events to all web clients, e.g. force a reload, or influence the check at startup through the keys `client-reload.*`. That's the same trust as for the other events, which can already go to any user. The web client accepts a spread of at most 24 hours and a countdown of at most one hour.

### Command

`opencloud web reload-clients` sends an event by hand, e.g. after changing theme files on disk:

```bash
opencloud web reload-clients --mode=config|theme|page [--force] [--countdown 60s] [--spread 2m]
```

Without `--spread`, the configured spread applies, computed dynamically if enabled, and the command prints it. Its `page` events reach every client, also those that loaded the page a moment ago.

## Miscellaneous

Please note that OpenCloud, in particular the web service, needs a restart to load new applications or changes to the `apps.yaml` file. After the restart, the web clients are asked to reload the page, see [Updating Web Clients](#updating-web-clients).

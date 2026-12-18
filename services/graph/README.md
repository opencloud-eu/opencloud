# Graph

The graph service provides the Graph API which is a RESTful web API used to access OpenCloud
resources. It is inspired by the [Microsoft Graph API](https://learn.microsoft.com/en-us/graph/use-the-api)
and can be used by clients or other services or extensions. Visit the [Libre Graph API](https://docs.opencloud.eu/swagger/libre-graph-api/)
for a detailed specification of the API implemented by the graph service.

## Sequence Diagram

The following image gives an overview of the scenario when a client requests to list available spaces the user has access to. To do so, the client is directed with his request automatically via the proxy service to the graph service.

<img src="https://raw.githubusercontent.com/opencloud-eu/opencloud/main/services/graph/images/mermaid-graph.svg" width="900" />

## Users and Groups API

The graph service provides endpoints for querying users and groups. It features two different backend implementations:
  * `ldap`: This is currently the default backend. It queries user and group information from an
    LDAP server. Depending on the configuration, it can also be used to manage (create, update,
    delete) users and groups provided by an LDAP server.
  * `cs3`: This backend queries users and groups using the CS3 identity APIs as implemented by the
    `users` and `groups` service. This backend is currently still experimental and only implements a
    subset of the Libre Graph API. It should not be used in production.

### LDAP Configuration

The LDAP backend is configured using a set of environment variables. A detailed list of all the
available configuration options can be found in the [documentation](https://docs.opencloud.eu/docs/dev/server/services/graph/environment-variables).
The LDAP related options are prefixed with `OC_LDAP_` (or `GRAPH_LDAP_` for settings specific to graph service).

#### Read-Only Access to Existing LDAP Servers

To connect the graph service to an existing LDAP server, set `OC_LDAP_SERVER_WRITE_ENABLED` to
`false` to prevent the graph service from sending write operations to the LDAP server. Also set the
various `OC_LDAP_*` environment variables to match the configuration of the LDAP server you are connecting
to. A more detailed explanation can be found [here](https://docs.opencloud.eu/docs/admin/configuration/authentication-and-user-management/.

#### Using a Write Enabled LDAP Server

To use the graph service for managing (create, update, delete) users and groups, a write enabled LDAP
server is required. In the default configuration, the graph service will use the simple LDAP server
that is bundled with OpenCloud in the `idm` service which provides all the required features.
It is also possible to setup up an external LDAP server with write access for use with OpenCloud. It is
recommend to use OpenLDAP for this. The LDAP server needs to fulfill a couple of requirements with
respect to the available schema:
  * The LDAP server must provide the `inetOrgPerson` object class for users and the `groupOfNames`
    object class for groups.
  * The graph service maintains a few additional attributes for users and groups that are not
    available in the standard LDAP schema. An schema file, ready to use with OpenLDAP, defining those
    additional attributes is available [here](https://github.com/opencloud-eu/opencloud-compose/blob/main/config/ldap/schemas/10_opencloud_schema.ldif)

## Query Filters Provided by the Graph API

Some API endpoints provided by the graph service allow to specify query filters. The filter syntax
is based on the [OData Specification](https://docs.oasis-open.org/odata/odata/v4.01/odata-v4.01-part1-protocol.html#sec_SystemQueryOptionfilter).
See the [Libre Graph API](https://docs.opencloud.eu/swagger/libre-graph-api/#/users/ListUsers) for examples
on the filters supported when querying users.

## Space Images

The image of a space is a file in the space, usually in its `.space` folder. A space manager
uploads the file, and then assigns it with `PATCH /graph/v1.0/drives/{drive-id}` (or
`PATCH /graph/v1beta1/drives/{drive-id}`, which works the same way), naming the id of the file in
the `image` entry of `special`:

```bash
# upload the image into the .space folder of the space; the response header
# OC-FileId holds the id of the file
curl -i -X PUT -H "Authorization: Bearer $TOKEN" --data-binary @image.png \
  "https://cloud.example.com/dav/spaces/$DRIVE_ID/.space/image.png"

# assign the file as the image of the space
curl -X PATCH -H "Authorization: Bearer $TOKEN" -H "Content-Type: application/json" \
  -d '{"special": [{"specialFolder": {"name": "image"}, "id": "'"$FILE_ID"'"}]}' \
  "https://cloud.example.com/graph/v1.0/drives/$DRIVE_ID"
```

Clients only ever show a space image as a thumbnail. A file that is too large for the thumbnail
generator is therefore never shown at all: the space would keep a broken image, and nobody would
get an error.

So the graph service looks at the size of the file when it is assigned, and refuses a file above
the limit with `413 Request Entity Too Large`, without changing the space:

```json
{
  "error": {
    "code": "invalidRequest",
    "message": "the space image is too large: 73400320 bytes, the maximum is 50000000 bytes",
    "innererror": {
      "date": "2026-11-13T15:04:05Z",
      "request-id": "..."
    }
  }
}
```

The space keeps the image it had, as long as that is a different file. A client that overwrites the
file of the current image with the new content has replaced that content already, so the space
then shows no image.

The limit is the one of the thumbnail generator, which the graph service reads under the same names
as the webdav and thumbnails services: `OC_THUMBNAILS_MAX_INPUT_IMAGE_FILE_SIZE`, `50MB` by default.
An empty value means unlimited.

Setting the limit there sets it for all three services:

```bash
# space images, and thumbnails in general, up to 100 MB
OC_THUMBNAILS_MAX_INPUT_IMAGE_FILE_SIZE=100MB
```

`OC_SPACE_IMAGE_THUMBNAILS_MAX_INPUT_IMAGE_FILE_SIZE` sets a limit for space images alone. It only
makes sense to set it lower than the limit of the thumbnail generator: a space image between the two
would be accepted, but not shown.

```bash
# thumbnails up to 100 MB, but space images only up to 10 MB
OC_THUMBNAILS_MAX_INPUT_IMAGE_FILE_SIZE=100MB
OC_SPACE_IMAGE_THUMBNAILS_MAX_INPUT_IMAGE_FILE_SIZE=10MB
```

Only the file size is checked. The thumbnail generator also has limits for the width and the height
of an image (`THUMBNAILS_MAX_INPUT_WIDTH` and `THUMBNAILS_MAX_INPUT_HEIGHT`), and for the number of
frames of an animation. The graph service can't check those without reading the whole image, so a
small file with too many pixels is still accepted, and still not shown. The space readme has no
size limit.

## Schema Extensions

A schema extension adds a group of typed properties to files and folders, for example the project data an app keeps on a file. The definitions are part of the configuration: they are read from the YAML files that `OC_SCHEMA_EXTENSIONS_FILE_LOCATION` lists, a comma-separated list of paths or glob patterns like `/web/apps/*/extensions.yaml`, so an app can bring its own file. The `graph`, `search` and `frontend` services read the option and need to see the same files. There is no API to change the definitions, `GET /graph/v1beta1/schemaExtensions` lists them.

```yaml
schemaExtensions:
  - id: contoso_project
    description: Project tracking
    targetTypes:
      - driveItem
    properties:
      - name: status
        type: String
        fullText: true
      - name: priority
        type: Integer
      - name: due
        type: DateTime
      - name: labels
        type: Collection(String)
```

*   `id` is a prefix and a name joined by an underscore, made of letters and digits. An id can be defined in one file only.
*   `targetTypes` only takes `driveItem`.
*   `type` is one of `String`, `Integer`, `Double`, `Boolean`, `DateTime`, `GeoCoordinates`, or a `Collection(...)` of one of the first five.
*   `fullText: true` on a string property makes its values part of the full text search: a search word without a key and a search of the file content (`content:`) find them, and `extensions:` searches only them.
*   `status: Deprecated` on a schema extension and `deprecated: true` on a property mark what is going to be removed. Both still work.

The data of a schema extension is a property of the driveItem, named by the id. It is written with `PATCH /graph/v1beta1/drives/{drive-id}/items/{item-id}` and returned when `$select` names the id, on search hits when the `fields` of the request name it. Over WebDAV the properties are in the namespace `http://opencloud.eu/ns/extensions/{id}`. Every property is a search field with the key `{id}.{property}`, for example `contoso_project.priority>3`.

A definition can grow, and it can lose a property or go away as a whole: the values stay stored but are no longer returned or found, and come back when the definition does. The type of a property cannot change. The search index keeps the type a property had, so the `search` service refuses to start when a property comes with another type, and names the property in its error.

## Caching

The `graph` service can use a configured store via `GRAPH_CACHE_STORE`. Possible stores are:
  -   `memory`: Basic in-memory store and the default.
  -   `nats-js-kv`: Stores data using key-value-store feature of [nats jetstream](https://docs.nats.io/nats-concepts/jetstream/key-value-store)
  -   `noop`: Stores nothing. Useful for testing. Not recommended in production environments.

Other store types may work but are not supported currently.

Store specific notes:
  -   When using `nats-js-kv` it is recommended to set `OC_CACHE_STORE_NODES` to the same value as `OC_EVENTS_ENDPOINT`. That way the cache uses the same nats instance as the event bus.
  -   When using the `nats-js-kv` store, it is possible to set `OC_CACHE_DISABLE_PERSISTENCE` to instruct nats to not persist cache data on disc.

## Keycloak Configuration For The Personal Data Export

If Keycloak is used for authentication, GDPR regulations require to add all personal identifiable information that Keycloak has about the user to the personal data export. To do this, the following environment variables must be set:

*   `OC_KEYCLOAK_BASE_PATH` - The URL to the keycloak instance.
*   `OC_KEYCLOAK_CLIENT_ID` - The client ID of the client that is used to authenticate with keycloak, this client has to be able to list users and get the credential data.
*   `OC_KEYCLOAK_CLIENT_SECRET` - The client secret of the client that is used to authenticate with keycloak.
*   `OC_KEYCLOAK_CLIENT_REALM` - The realm the client is defined in.
*   `OC_KEYCLOAK_USER_REALM` - The realm the OpenCloud users are defined in.
*   `OC_KEYCLOAK_INSECURE_SKIP_VERIFY` - If set to true, the TLS certificate of the keycloak instance is not verified.

### Keycloak Client Configuration

The client that is used to authenticate with keycloak has to be able to list users and get the credential data. To do this, the following  roles have to be assigned to the client and they have to be about the realm that contains the OpenCloud users:

*   `view-users`
*   `view-identity-providers`
*   `view-realm`
*   `view-clients`
*   `view-events`
*   `view-authorization`

:::note
These roles are only available to assign if the client is in the `master` realm.
:::

## Rate Limit For The Personal Data Export

Every personal data export collects the data of the user and writes it to a file in the user's personal space, which takes time and resources. To keep users from starting exports over and over, the number of exports a user can start is limited to 5 per minute. Further requests within the same minute are answered with the HTTP status `429 Too Many Requests` and a `Retry-After` header that tells the client how long to wait at most before trying again.

The limit can be changed with `GRAPH_EXPORT_PERSONAL_DATA_RATE_LIMIT`, for example to allow 2 exports per minute:

```bash
GRAPH_EXPORT_PERSONAL_DATA_RATE_LIMIT=2
```

Setting it to `0` disables the limit.

Every instance of the `graph` service counts the requests on its own, in memory. When several instances run behind a load balancer, a user can start up to this number of exports per minute on each of them, and a restart of an instance resets its counts.

## Translations

The `graph` service has embedded translations sourced via transifex to provide a basic set of translated languages. These embedded translations are available for all deployment scenarios. In addition, the service supports custom translations, though it is currently not possible to just add custom translations to embedded ones. If custom translations are configured, the embedded ones are not used. To configure custom translations, the `GRAPH_TRANSLATION_PATH` environment variable needs to point to a base folder that will contain the translation files. This path must be available from all instances of the graph service, a shared storage is recommended. Translation files must be of type  [.po](https://www.gnu.org/software/gettext/manual/html_node/PO-Files.html#PO-Files) or [.mo](https://www.gnu.org/software/gettext/manual/html_node/Binaries.html). For each language, the filename needs to be `graph.po` (or `graph.mo`) and stored in a folder structure defining the language code. In general the path/name pattern for a translation file needs to be:

```text
{GRAPH_TRANSLATION_PATH}/{language-code}/LC_MESSAGES/graph.po
```

The language code pattern is composed of `language[_territory]` where  `language` is the base language and `_territory` is optional and defines a country.

For example, for the language `de`, one needs to place the corresponding translation files to `{GRAPH_TRANSLATION_PATH}/de_DE/LC_MESSAGES/graph.po`.

<!-- also see the notifications readme -->

:::warning
For the time being, the embedded OpenCloud Web frontend only supports the main language code but does not handle any territory. When strings are available in the language code `language_territory`, the web frontend does not see it as it only requests `language`. In consequence, any translations made must exist in the requested `language` to avoid a fallback to the default.
:::

### Translation Rules

*   If a requested language code is not available, the service tries to fall back to the base language if available. For example, if the requested language-code `de_DE` is not available, the service tries to fall back to translations in the `de` folder.
*   If the base language `de` is also not available, the service falls back to the system's default English (`en`),
which is the source of the texts provided by the code.

## Default Language

The default language can be defined via the `OC_DEFAULT_LANGUAGE` environment variable. See the `settings` service for a detailed description.

## Unified Role Management

Unified Roles are roles granted a user for sharing and can be enabled or disabled. A CLI command is provided to list existing roles and their state among other data.

:::info
Note that a disabled role does not lose previously assigned permissions. It only means that the role is not available for new assignments.
:::

The following roles are **enabled** by default:

| Role                       | UID                                    |
|----------------------------|----------------------------------------|
| `UnifiedRoleViewerID`      | `b1e2218d-eef8-4d4c-b82d-0f1a1b48f3b5` |
| `UnifiedRoleSpaceViewerID` | `a8d5fe5e-96e3-418d-825b-534dbdf22b99` |
| `UnifiedRoleEditorID`      | `fb6c3e19-e378-47e5-b277-9732f9de6e21` |
| `UnifiedRoleSpaceEditorID` | `58c63c02-1d89-4572-916a-870abc5a1b7d` |
| `UnifiedRoleFileEditorID`  | `2d00ce52-1fc2-4dbc-8b95-a73b73395f5a` |
| `UnifiedRoleEditorLiteID`  | `1c996275-f1c9-4e71-abdf-a42f6495e960` |
| `UnifiedRoleManagerID`     | `312c0871-5ef7-4b3a-85b6-0e4074c64049` |

The following roles are **disabled** by default:

| Role                                                     | UID                                    |
|----------------------------------------------------------|----------------------------------------|
| `UnifiedRoleSecureViewerID`                              | `aa97fe03-7980-45ac-9e50-b325749fd7e6` |
| `UnifiedRoleSpaceViewerWithVersionsID`                   | `3de465fc-6e17-4839-8b8a-a77cc497878b` |
| `UnifiedRoleSpaceEditorWithoutVersionsID`                | `3284f2d5-0070-4ad8-ac40-c247f7c1fb27` |
| `UnifiedRoleSpaceEditorWithoutTrashbinID`                | `8f4701d9-c68f-4109-a482-88e22ee32805` |
| `UnifiedRoleSpaceEditorWithoutVersionsWithoutTrashbinID` | `a5f73816-4d4b-452d-8973-3b61c3d0bed4` |
| `UnifiedRoleViewerListGrantsID`                          | `d5041006-ebb3-4b4a-b6a4-7c180ecfb17d` |
| `UnifiedRoleEditorListGrantsID`                          | `e8ea8b21-abd4-45d2-b893-8d1546378e9e` |
| `UnifiedRoleEditorListGrantsWithVersionsID`              | `0911d62b-1e3f-4778-8b1b-903b7e4e8476` |
| `UnifiedRoleFileEditorListGrantsID`                      | `c1235aea-d106-42db-8458-7d5610fb0a67` |
| `UnifiedRoleFileEditorListGrantsWithVersionsID`          | `b173329d-cf2e-42f0-a595-ee410645d840` |
| `UnifiedRoleViewerWithVersionsID`                        | `d1e2218d-eef8-4d4c-b82d-0f1a1b48f3b5` |
| `UnifiedRoleEditorWithVersionsID`                        | `b8c6e1c9-5d2a-4f0e-9c3b-1a2b3c4d5e6f` |
| `UnifiedRoleFileEditorWithVersionsID`                    | `3d00ce52-1fc2-4dbc-8b95-a73b73395f5a` |
| `UnifiedRoleDeniedID`                                    | `63e64e19-8d43-42ec-a738-2b6af2610efa` |

The list of disabled roles is defined in `_disabledByDefaultUnifiedRoleRoleIDs` in `pkg/config/defaults/defaultconfig.go`.

To enable disabled roles like the `UnifiedRoleSecureViewerID`, you must provide the UID(s) by one of the following methods:

- Using the `GRAPH_AVAILABLE_ROLES` environment variable.
- Setting the `available_roles` configuration value.

The following CLI command simplifies the process of finding out which UID belongs to which role:

```bash
opencloud graph list-unified-roles
```

The output of this command includes the following information for each role:

* `Label`\
  A short, stable name of the role.
* `UID`\
  The unique identifier of the role.
* `Enabled`\
  Whether the role is enabled or not.
* `Description`\
  A short description of the role.
* `Condition`
* `Allowed resource actions`

**Example output (shortened)**

```bash
+--------------------------------------+----------+--------------------------------+--------------------------------+------------------------------------------+
|                 UID                  | ENABLED  |          DESCRIPTION           |           CONDITION            |         ALLOWED RESOURCE ACTIONS         |
+--------------------------------------+----------+--------------------------------+--------------------------------+------------------------------------------+
| a8d5fe5e-96e3-418d-825b-534dbdf22b99 | enabled  | View and download.             | exists @Resource.Root          | libre.graph/driveItem/path/read          |
|                                      |          |                                |                                | libre.graph/driveItem/quota/read         |
|                                      |          |                                |                                | libre.graph/driveItem/content/read       |
|                                      |          |                                |                                | libre.graph/driveItem/permissions/read   |
|                                      |          |                                |                                | libre.graph/driveItem/children/read      |
|                                      |          |                                |                                | libre.graph/driveItem/deleted/read       |
|                                      |          |                                |                                | libre.graph/driveItem/basic/read         |
+--------------------------------------+----------+--------------------------------+--------------------------------+------------------------------------------+
```

### Allowed Resource Actions

The permissions of a role are Libre Graph actions on the shared `driveItem`. Each action maps to exactly one [CS3 ResourcePermission](https://cs3org.github.io/cs3apis/#cs3.storage.provider.v1beta1.ResourcePermissions) of the storage:

| Action                                     | CS3 permission           | Meaning                                           |
|--------------------------------------------|--------------------------|---------------------------------------------------|
| `libre.graph/driveItem/basic/read`         | `stat`                   | See the item and its details (name, size, date)   |
| `libre.graph/driveItem/path/read`          | `get_path`               | See where the item is located                     |
| `libre.graph/driveItem/quota/read`         | `get_quota`              | See the quota                                     |
| `libre.graph/driveItem/children/read`      | `list_container`         | List the contents of a folder                     |
| `libre.graph/driveItem/content/read`       | `initiate_file_download` | Download and open files                           |
| `libre.graph/driveItem/upload/create`      | `initiate_file_upload`   | Upload files and save changes                     |
| `libre.graph/driveItem/children/create`    | `create_container`       | Create folders                                    |
| `libre.graph/driveItem/path/update`        | `move`                   | Rename and move                                   |
| `libre.graph/driveItem/standard/delete`    | `delete`                 | Delete                                            |
| `libre.graph/driveItem/versions/read`      | `list_file_versions`     | List the versions of a file                       |
| `libre.graph/driveItem/versions/update`    | `restore_file_version`   | Restore a version                                 |
| `libre.graph/driveItem/deleted/read`       | `list_recycle`           | List deleted items                                |
| `libre.graph/driveItem/deleted/update`     | `restore_recycle_item`   | Restore deleted items                             |
| `libre.graph/driveItem/deleted/delete`     | `purge_recycle`          | Empty the trash bin                               |
| `libre.graph/driveItem/permissions/read`   | `list_grants`            | See who has access                                |
| `libre.graph/driveItem/permissions/create` | `add_grant`              | Add people                                        |
| `libre.graph/driveItem/permissions/update` | `update_grant`           | Change the access of people                       |
| `libre.graph/driveItem/permissions/delete` | `remove_grant`           | Remove people                                     |
| `libre.graph/driveItem/permissions/deny`   | `deny_grant`             | Deny access (Experimental, candidate for removal) |

The conversion is implemented in `CS3ResourcePermissionsToLibregraphActions` and `PermissionsToCS3ResourcePermissions` in `pkg/unifiedrole/conversion.go`.

## API Handlers

To specialize `graph` service instances in order to scale them independently, it is possible to disable its API handlers:

* `GRAPH_HTTP_DISABLE`: when set to `true`, the service does not listen on HTTP and only consumes events (defaults to `false`)
* `GRAPH_EVENTS_DISABLE_CONSUMER`: when set to `true`, the service does not consome events and only listens on HTTP (defaults to `false`)

## Metrics

Metrics are disabled by default, and must be enabled using the following environment variables:

* `GRAPH_LDAP_METRICS_DISABLE`: set to `false` to enable metrics for the duration of outbound LDAP client operations (defaults to `true`)
* `GRAPH_HTTP_METRICS_DISABLE`: set to `false` to enable metrics for the duration of inbound Graph HTTP API requests (defaults to `true`)
* `GRAPH_IDENTITY_BACKEND_METRICS_DISABLE`: set to `false` to enable metrics for the duration of Graph identity backend operations (defaults to `true`)

The `graph` service provides the following metrics:

| Name | Description |
| ---- | ----------- |
| `opencloud_graph_build_info{version=...}` | Contains a label `version` that is set to the current version of the service, and always has a value of `1` |
| `opencloud_graph_events_enabled` | Is set to `1` if the Events API handler is enabled, or `0` if not |
| `opencloud_graph_http_enabled` | Is set to `1` if the HTTP API handler is enabled, or `0` if not |
| `opencloud_graph_events{event=...,result=...}` | Counts the number of events that have been consumed, with a `event` label that contains the name of the event, and a `result` label that is set to `success` or `failure` |
| `opencloud_graph_events_invalid` | Counts the number of invalid events that are malformed or are missing required data |
| `opencloud_graph_events_unsupported` | Counts the numbef of consumed events that cannot be processes by this service, should always be `0` |
| `opencloud_graph_user_password_changes{result=...,reason=...}` | Counts the number of user password change attempts, including the reason for failure when `result`=`failure` |
| `opencloud_graph_http_request_duration_seconds{method=...,path=...,version=...,resource=...,code=...,result=...}` | Histogram that measures the duration of Graph HTTP API requests, in buckets |
| `opencloud_graph_http_requests` | Gauge that counts the number of concurrent inbound HTTP requests to the Graph API |
| `opencloud_graph_ldap_client_operation_duration_seconds{uri=...,write=...,operation=...,result=...}` | Histogram that measures the duration of outbound LDAP operations |
| `opencloud_graph_ldap_client_operations{uri=...,write=...}` | Gauge that counts the number of concurrent outbound LDAP operations |
| `opencloud_graph_identity_backend_api_duration_seconds{type=...,operation=...,result=...}` | Histogram that measures the duration of requests to the Graph identity backend, in buckets |

To create some moderate load on a running `opencloud` instance, one can use the k6 script `load_test.js` as follows:

```bash
k6 run --vus=10 --duration=3m ./load_test.js
```

The following environment variables can be used to influence its behavior:

 * `BASE_URL`: defaults to `https://localhost:9200`
 * `USERNAME`: defaults to `alan`
 * `PASSWORD`: defaults to `demo`

For example, to use a different user and a different URL:

```bash
k6 run --vus=10 --duration=3m -e USERNAME=lynn -e BASE_URL=https://localhost:9201 ./load_test.js
```

It is not meant to be a feature test suite, but merely a small k6 script to generate some read-only load in order to make Grafana displays.

### Graph User Password Change Counter Metric

For `opencloud_graph_user_password_changes`:

* `result` is either
  * `success`: when the password was changed successfully
  * `failure`: when the password could not be changed, the reason being tracked in the `reason` label
* `reason` is either
  * empty when `result` is `success`
  * `invalid`: when parameters were invalid, such as the new password being an empty password
  * `error`: when an error prevented the password change, such as a network failure
  * `wrong-password`: when the password change was refused because the current password is wrong

### Graph Inbound HTTP Request Duration Metrics

For `opencloud_graph_http_request_duration_seconds`:

* `method` is the HTTP method (`GET`, `PUT`, ...)
* `path` is the canonical request path with placeholders (e.g. `/v1beta1/drives/{driveID}/root/children`)
* `version` is the Graph API version (`v1beta` or `v1.0`)
* `resource` is the top-level resource after the version (`me`, `application`, `drives`, ...)
* `code` is the resulting HTTP status code (`200`, `404`, `500`, ...)
* `result` is one of `success`, `client-error`, `server-error`

### Graph Outbound LDAP Operation Duration Metrics

For `opencloud_graph_ldap_client_operation_duration_seconds`:

* `operation` is the name of the LDAP operation (`add`, `delete`, `modify`, `modify-dn`, ...)
* `result` is either `success`, `failure`, `read-only` (when attempting a write operation on a LDAP server that is configured as read-only in OpenCloud) or `not-found`
* `uri` contains the LDAP server URI the client is connected to
* `write` is set to `1` if the LDAP client is allowed to perform write operations, or to `0` if it is configured to be read-only

### Graph Identity Backend API Duration Metrics

* `type` is the type of the identity backend that is being used (`ldap` or `cs3`)
* `operation` is the name of the API operation (`create-user`, `get-users`, ...)
* `result` is `success`, `failure` or `not-found`



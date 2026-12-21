# Settings

The `settings` service provides functionality for other services to register new settings as well as storing and retrieving the respective settings' values.

## Settings Managed

The settings service is currently used for managing the:

*   users' `profile` settings like the language and the email notification settings,
*   possible user roles and their respective permissions,
*   assignment of roles to users.

As an example, user profile settings that can be changed in the Web UI must be persistent.

The settings service persists the settings data via the `storage-system` service.

<!--- Note: The diagramm is outdate, leaving it here for a future rework
The diagram shows how the settings service integrates into OpenCloud:

The diagram shows how the settings service integrates into OpenCloud:

```mermaid
graph TD
    ows ---|"listSettingsBundles(),<br>saveSettingsValue(value)"| os[opencloud-settings]
    owc ---|"listSettingsValues()"| sdk[oC SDK]
    sdk --- sdks{opencloud-settings<br>available?}
    sdks ---|"yes"| os
    sdks ---|"no"| defaults[Use set of<br>default values]
    oa[OpenCloud services<br>e.g. opencloud-accounts] ---|"saveSettingsBundle(bundle)"| os
```
-->

## Caching

The `settings` service caches the results of queries against the storage backend to provide faster responses. The content of this cache is independent of the cache used in the `storage-system` service as it caches directory listing and settings content stored in files.

The store used for the cache can be configured using the `SETTINGS_CACHE_STORE` environment variable. Possible stores are:
  -   `memory`: Basic in-memory store and the default.
  -   `nats-js-kv`: Stores data using key-value-store feature of [nats jetstream](https://docs.nats.io/nats-concepts/jetstream/key-value-store)
  -   `noop`: Stores nothing. Useful for testing. Not recommended in production environments.

Other store types may work but are not supported currently.

Note: The service can only be scaled if not using `memory` store and the stores are configured identically over all instances!


Note that if you have used one of the deprecated stores, you should reconfigure to one of the supported ones as the deprecated stores will be removed in a later version.

Store specific notes:
  -   When using `nats-js-kv` it is recommended to set `OC_CACHE_STORE_NODES` to the same value as `OC_EVENTS_ENDPOINT`. That way the cache uses the same nats instance as the event bus.
  -   When using the `nats-js-kv` store, it is possible to set `OC_CACHE_DISABLE_PERSISTENCE` to instruct nats to not persist cache data on disc.

## Settings Management

OpenCloud services can register *settings bundles* with the settings service.

## Settings Usage

Services can set or query OpenCloud *setting values* of a user from settings bundles.

## Service Accounts

The settings service needs to know the IDs of service accounts but it doesn't need their secrets. They can be configured using the `SETTINGS_SERVICE_ACCOUNTS_IDS` envvar. When only using one service account `OC_SERVICE_ACCOUNT_ID` can also be used. All configured service accounts will get a hidden 'service-account' role. This role contains all permissions the service account needs but will not appear calls to the list roles endpoint. It is not possible to assign the 'service-account' role to a normal user.

## Translations

The `settings` service has embedded translations sourced via transifex to provide a basic set of translated languages. These embedded translations are available for all deployment scenarios. In addition, the service supports custom translations, though it is currently not possible to just add custom translations to embedded ones. If custom translations are configured, the embedded ones are not used. To configure custom translations, the `SETTINGS_TRANSLATION_PATH` environment variable needs to point to a base folder that will contain the translation files. This path must be available from all instances of the userlog service, a shared storage is recommended. Translation files must be of type  [.po](https://www.gnu.org/software/gettext/manual/html_node/PO-Files.html#PO-Files) or [.mo](https://www.gnu.org/software/gettext/manual/html_node/Binaries.html). For each language, the filename needs to be `settings.po` (or `settings.mo`) and stored in a folder structure defining the language code. In general the path/name pattern for a translation file needs to be:

```text
{SETTINGS_TRANSLATION_PATH}/{language-code}/LC_MESSAGES/settings.po
```

The language code pattern is composed of `language[_territory]` where  `language` is the base language and `_territory` is optional and defines a country.

For example, for the language `de`, one needs to place the corresponding translation files to `{SETTINGS_TRANSLATION_PATH}/de_DE/LC_MESSAGES/settings.po`.

<!-- also see the notifications readme -->

Important: For the time being, the embedded OpenCloud Web frontend only supports the main language code but does not handle any territory. When strings are available in the language code `language_territory`, the web frontend does not see it as it only requests `language`. In consequence, any translations made must exist in the requested `language` to avoid a fallback to the default.

### Translation Rules

*   If a requested language code is not available, the service tries to fall back to the base language if available. For example, if the requested language-code `de_DE` is not available, the service tries to fall back to translations in the `de` folder.
*   If the base language `de` is also not available, the service falls back to the system's default English (`en`),
which is the source of the texts provided by the code.

## Default Language

The default language can be defined via the `OC_DEFAULT_LANGUAGE` environment variable. If this variable is not defined, English will be used as default. The value has the ISO 639-1 format ("de", "en", etc.) and is limited by the list supported languages. This setting can be used to set the default language for notification and invitation emails.

Important developer note: the list of supported languages is at the moment not easy defineable, as it is the minimum intersection of languages shown in the WebUI and languages defined in the OpenCloud code for the use of notifications and userlog. Even more, not all languages where there are translations available on transifex, are available in the WebUI respectively for OpenCloud notifications, and the translation rate for existing languages is partially not that high. You will see therefore quite often English default strings though a supported language may exist and was selected.

The `OC_DEFAULT_LANGUAGE` setting impacts the `notification` and `userlog` services and the WebUI. Note that translations must exist for all named components to be presented correctly.

*   If  `OC_DEFAULT_LANGUAGE` **is not set**, the expected behavior is:
    *   The `notification` and `userlog` services and the WebUI use English by default until a user sets another language in the WebUI via _Account -> Language_.
    *    If a user sets another language in the WebUI in _Account -> Language_, then the `notification` and `userlog` services and WebUI use the language defined by the user. If no translation is found, it falls back to English.

*   If  `OC_DEFAULT_LANGUAGE` **is set**, the expected behavior is:
    *   The `notification` and `userlog` services and the WebUI use `OC_DEFAULT_LANGUAGE`  by default until a user sets another language in the WebUI via _Account -> Language_.
    *   If a user sets another language in the WebUI in _Account -> Language_, the `notification` and `userlog` services and WebUI use the language defined by the user. If no translation is found, it falls back to `OC_DEFAULT_LANGUAGE` and then to English.

## Custom Roles

It is possible to define custom roles that contain custom permissions. Set `SETTINGS_BUNDLES_PATH` to the path of a `json` file containing the roles.

The roles are bootstrapped when OpenCloud starts for the first time. To prevent the default OpenCloud roles (`admin`, `user`) from being created, `SETTINGS_BUNDLES_PATH` must be configured before that first start. If OpenCloud has already been started without `SETTINGS_BUNDLES_PATH`, configuring it later does not remove the existing default roles. On subsequent starts, roles defined in the referenced file are added or updated, but roles that already exist in the system and are omitted from the file are not deleted. This avoids dangling role assignments for users whose assigned role would otherwise no longer exist.

Role Example:
```json
[
    {
        "id": "38071a68-456a-4553-846a-fa67bf5596cc", // ID of the role. Recommendation is to use a random uuidv4. But any unique string will do.
        "name": "user-light",                         // Internal name of the role. This is used by the system to identify the role. Any string will do here, but it should be unique among the other roles.
        "type": "TYPE_ROLE",                          // Always use `TYPE_ROLE`
        "extension": "opencloud-roles",               // Always use `opencloud-roles`
        "displayName": "User Light",                  // DisplayName of the role used in webui
        "settings": [
        ],                                            // Permissions attached to the role. See Details below.
        "resource": {
            "type": "TYPE_SYSTEM"                     // Always use `TYPE_SYSTEM`
        }
    }
]
```

To create custom roles:
* Copy the role example to a `json` file.
* Change `id`, `name`, and `displayName` to your liking.
* Copy the desired permissions from the `user-all-permissions` example below to the `settings` array of the role.
* Set the `SETTINGS_BUNDLES_PATH` envvar to the path of the json file and start OpenCloud.

Example File:
```json
[
    {
        "id": "38071a68-456a-4553-846a-fa67bf5596cc",
        "name": "user-1-permission",
        "type": "TYPE_ROLE",
        "extension": "opencloud-roles",
        "displayName": "User with one permission only",
        "settings": [
            {
                "id": "7d81f103-0488-4853-bce5-98dcce36d649",
                "name": "Language.ReadWrite",
                "displayName": "Permission to read and set the language",
                "permissionValue": {
                    "operation": "OPERATION_READWRITE",
                    "constraint": "CONSTRAINT_OWN"
                },
                "resource": {
                    "type": "TYPE_SETTING",
                    "id": "aa8cfbe5-95d4-4f7e-a032-c3c01f5f062f"
                }
            }
        ],
        "resource": {
            "type": "TYPE_SYSTEM"
        }
    },
    {
        "id": "71881883-1768-46bd-a24d-a356a2afdf7f",
        "name": "user-all-permissions",
        "type": "TYPE_ROLE",
        "extension": "opencloud-roles",
        "displayName": "User with all available permissions",
        "settings": [
            {
                "id": "8e587774-d929-4215-910b-a317b1e80f73",
                "name": "Accounts.ReadWrite",
                "displayName": "Account Management",
                "description": "This permission gives full access to everything that is related to account management.",
                "permissionValue": {
                    "operation": "OPERATION_READWRITE",
                    "constraint": "CONSTRAINT_ALL"
                },
                "resource": {
                    "type": "TYPE_USER",
                    "id": "all"
                }
            },
            {
                "id": "4e41363c-a058-40a5-aec8-958897511209",
                "name": "AutoAcceptShares.ReadWriteDisabled",
                "displayName": "enable/disable auto accept shares",
                "permissionValue": {
                    "operation": "OPERATION_READWRITE",
                    "constraint": "CONSTRAINT_OWN"
                },
                "resource": {
                    "type": "TYPE_SETTING",
                    "id": "ec3ed4a3-3946-4efc-8f9f-76d38b12d3a9"
                }
            },
            {
                "id": "ed83fc10-1f54-4a9e-b5a7-fb517f5f3e01",
                "name": "Logo.Write",
                "displayName": "Change logo",
                "description": "This permission permits to change the system logo.",
                "permissionValue": {
                    "operation": "OPERATION_READWRITE",
                    "constraint": "CONSTRAINT_ALL"
                },
                "resource": {
                    "type": "TYPE_SYSTEM"
                }
            },
            {
                "id": "11516bbd-7157-49e1-b6ac-d00c820f980b",
                "name": "PublicLink.Write",
                "displayName": "Write publiclink",
                "description": "This permission allows creating public links.",
                "permissionValue": {
                    "operation": "OPERATION_WRITE",
                    "constraint": "CONSTRAINT_ALL"
                },
                "resource": {
                    "type": "TYPE_SHARE"
                }
            },
            {
                "id": "069c08b1-e31f-4799-9ed6-194b310e7244",
                "name": "Shares.Write",
                "displayName": "Write share",
                "description": "This permission allows creating shares.",
                "permissionValue": {
                    "operation": "OPERATION_WRITE",
                    "constraint": "CONSTRAINT_ALL"
                },
                "resource": {
                    "type": "TYPE_SHARE"
                }
            },
            {
                "id": "79e13b30-3e22-11eb-bc51-0b9f0bad9a58",
                "name": "Drives.Create",
                "displayName": "Create Space",
                "description": "This permission allows creating new spaces.",
                "permissionValue": {
                    "operation": "OPERATION_READWRITE",
                    "constraint": "CONSTRAINT_ALL"
                },
                "resource": {
                    "type": "TYPE_SYSTEM"
                }
            },
            {
                "id": "50c9120a-1d85-44bc-92bb-e0226c03384a",
                "name": "Vaults.Create",
                "displayName": "Create end-to-end encrypted folders and spaces",
                "description": "This permission allows creating end-to-end encrypted folders in the own personal space (constraint own), or in all spaces and creating end-to-end encrypted spaces (constraint all).",
                "permissionValue": {
                    "operation": "OPERATION_WRITE",
                    "constraint": "CONSTRAINT_ALL"
                },
                "resource": {
                    "type": "TYPE_SYSTEM"
                }
            },
            {
                "id": "5de9fe0a-4bc5-4a47-b758-28f370caf169",
                "name": "Drives.DeletePersonal",
                "displayName": "Delete All Home Spaces",
                "description": "This permission allows deleting home spaces.",
                "permissionValue": {
                    "operation": "OPERATION_DELETE",
                    "constraint": "CONSTRAINT_ALL"
                },
                "resource": {
                    "type": "TYPE_SYSTEM"
                }
            },
            {
                "id": "fb60b004-c1fa-4f09-bf87-55ce7d46ac61",
                "name": "Drives.DeleteProject",
                "displayName": "Delete AllSpaces",
                "description": "This permission allows deleting all spaces.",
                "permissionValue": {
                    "operation": "OPERATION_DELETE",
                    "constraint": "CONSTRAINT_ALL"
                },
                "resource": {
                    "type": "TYPE_SYSTEM"
                }
            },
            {
                "id": "e9a697c5-c67b-40fc-982b-bcf628e9916d",
                "name": "ReadOnlyPublicLinkPassword.Delete",
                "displayName": "Delete Read-Only Public link password",
                "description": "This permission permits to opt out of a public link password enforcement.",
                "permissionValue": {
                    "operation": "OPERATION_WRITE",
                    "constraint": "CONSTRAINT_ALL"
                },
                "resource": {
                    "type": "TYPE_SHARE"
                }
            },
            {
                "id": "ad5bb5e5-dc13-4cd3-9304-09a424564ea8",
                "name": "EmailNotifications.ReadWriteDisabled",
                "displayName": "Disable Email Notifications",
                "permissionValue": {
                    "operation": "OPERATION_READWRITE",
                    "constraint": "CONSTRAINT_OWN"
                },
                "resource": {
                    "type": "TYPE_SETTING",
                    "id": "33ffb5d6-cd07-4dc0-afb0-84f7559ae438"
                }
            },
            {
                "id": "522adfbe-5908-45b4-b135-41979de73245",
                "name": "Groups.ReadWrite",
                "displayName": "Group Management",
                "description": "This permission gives full access to everything that is related to group management.",
                "permissionValue": {
                    "operation": "OPERATION_READWRITE",
                    "constraint": "CONSTRAINT_ALL"
                },
                "resource": {
                    "type": "TYPE_GROUP",
                    "id": "all"
                }
            },
            {
                "id": "7d81f103-0488-4853-bce5-98dcce36d649",
                "name": "Language.ReadWrite",
                "displayName": "Permission to read and set the language",
                "permissionValue": {
                    "operation": "OPERATION_READWRITE",
                    "constraint": "CONSTRAINT_ALL"
                },
                "resource": {
                    "type": "TYPE_SETTING",
                    "id": "aa8cfbe5-95d4-4f7e-a032-c3c01f5f062f"
                }
            },
            {
                "id": "4ebaa725-bfaa-43c5-9817-78bc9994bde4",
                "name": "Favorites.List",
                "displayName": "List Favorites",
                "description": "This permission allows listing favorites.",
                "permissionValue": {
                    "operation": "OPERATION_READ",
                    "constraint": "CONSTRAINT_OWN"
                },
                "resource": {
                    "type": "TYPE_SYSTEM"
                }
            },
            {
                "id": "016f6ddd-9501-4a0a-8ebe-64a20ee8ec82",
                "name": "Drives.List",
                "displayName": "List All Project Spaces",
                "description": "This permission allows listing all project spaces.",
                "permissionValue": {
                    "operation": "OPERATION_READ",
                    "constraint": "CONSTRAINT_ALL"
                },
                "resource": {
                    "type": "TYPE_SYSTEM"
                }
            },
            {
                "id": "b7c1f1d6-64fb-4c42-aad1-928aca0970e8",
                "name": "Drives.ListPersonal",
                "displayName": "List All Personal Spaces",
                "description": "This permission allows listing all personal spaces.",
                "permissionValue": {
                    "operation": "OPERATION_READ",
                    "constraint": "CONSTRAINT_ALL"
                },
                "resource": {
                    "type": "TYPE_SYSTEM"
                }
            },
            {
                "id": "b44b4054-31a2-42b8-bb71-968b15cfbd4f",
                "name": "Drives.ReadWrite",
                "displayName": "Manage project space properties",
                "description": "This permission allows managing project space properties such as name and description.",
                "permissionValue": {
                    "operation": "OPERATION_READWRITE",
                    "constraint": "CONSTRAINT_ALL"
                },
                "resource": {
                    "type": "TYPE_SYSTEM"
                }
            },
            {
                "id": "1759d0ab-201b-4e22-af09-992531cbdf92",
                "name": "Drives.ReadWritePersonal",
                "displayName": "Manage personal space properties",
                "description": "This permission allows managing personal space properties such as name and description.",
                "permissionValue": {
                    "operation": "OPERATION_READWRITE",
                    "constraint": "CONSTRAINT_ALL"
                },
                "resource": {
                    "type": "TYPE_SYSTEM"
                }
            },
            {
                "id": "a53e601e-571f-4f86-8fec-d4576ef49c62",
                "name": "Roles.ReadWrite",
                "displayName": "Role Management",
                "description": "This permission gives full access to everything that is related to role management.",
                "permissionValue": {
                    "operation": "OPERATION_READWRITE",
                    "constraint": "CONSTRAINT_ALL"
                },
                "resource": {
                    "type": "TYPE_USER",
                    "id": "all"
                }
            },
            {
                "id": "4e6f9709-f9e7-44f1-95d4-b762d27b7896",
                "name": "Drives.ReadWritePersonalQuota",
                "displayName": "Set Personal Space Quota",
                "description": "This permission allows managing personal space quotas.",
                "permissionValue": {
                    "operation": "OPERATION_READWRITE",
                    "constraint": "CONSTRAINT_ALL"
                },
                "resource": {
                    "type": "TYPE_SYSTEM"
                }
            },
            {
                "id": "977f0ae6-0da2-4856-93f3-22e0a8482489",
                "name": "Drives.ReadWriteProjectQuota",
                "displayName": "Set Project Space Quota",
                "description": "This permission allows managing project space quotas.",
                "permissionValue": {
                    "operation": "OPERATION_READWRITE",
                    "constraint": "CONSTRAINT_ALL"
                },
                "resource": {
                    "type": "TYPE_SYSTEM"
                }
            },
            {
                "id": "3d58f441-4a05-42f8-9411-ef5874528ae1",
                "name": "Settings.ReadWrite",
                "displayName": "Settings Management",
                "description": "This permission gives full access to everything that is related to settings management.",
                "permissionValue": {
                    "operation": "OPERATION_READWRITE",
                    "constraint": "CONSTRAINT_ALL"
                },
                "resource": {
                    "type": "TYPE_USER",
                    "id": "all"
                }
            },
            {
                "id": "cf3faa8c-50d9-4f84-9650-ff9faf21aa9d",
                "name": "Drives.ReadWriteEnabled",
                "displayName": "Space ability",
                "description": "This permission allows enabling and disabling spaces.",
                "permissionValue": {
                    "operation": "OPERATION_READWRITE",
                    "constraint": "CONSTRAINT_ALL"
                },
                "resource": {
                    "type": "TYPE_SYSTEM"
                }
            },
            {
                "id": "a54778fd-1c45-47f0-892d-655caf5236f2",
                "name": "Favorites.Write",
                "displayName": "Write Favorites",
                "description": "This permission allows marking files as favorites.",
                "permissionValue": {
                    "operation": "OPERATION_WRITE",
                    "constraint": "CONSTRAINT_OWN"
                },
                "resource": {
                    "type": "TYPE_FILE"
                }
            }
        ],
        "resource": {
            "type": "TYPE_SYSTEM"
        }
    }
]
```

## End-to-End Encryption

The clients encrypt the content of end-to-end encrypted folders and spaces before they upload it, so the server cannot read it, and server-side checks like the antivirus scan cannot inspect it. The `Vaults.Create` permission decides who gets the option to create such folders and spaces:

* With the constraint `own`, a user may create end-to-end encrypted folders in their own personal space.
* With the constraint `all`, a user may create end-to-end encrypted folders in every space they can create folders in, and create end-to-end encrypted spaces or turn existing spaces into such spaces if they may create or manage these spaces.

By default, all default roles hold the permission with the constraint `all`: `admin`, `spaceadmin`, `user` and `user-light`. End-to-end encryption is available to all users then, as before the permission existed.

### Turning End-to-End Encryption Off for Users

To turn end-to-end encryption off for users, for example because every file has to be scanned, set `SETTINGS_E2EE_FOR_USERS=false` and restart OpenCloud. If the services run separately, restarting the settings service is enough; the proxy sees the new role within 5 minutes.

* The `user` and `user-light` roles no longer hold the permission. The `admin` and `spaceadmin` roles keep it.
* Two additional default roles are the `user` role with the permission. To allow end-to-end encryption for single users, assign them one of these roles in the admin settings, like any other role. A user has exactly one role, so it replaces `user`.
  * `user-e2ee`, shown as "User (E2EE)", holds it with the constraint `all`: end-to-end encrypted folders in all spaces, and end-to-end encrypted spaces.
  * `user-e2ee-personal`, shown as "User (E2EE in personal space)", holds it with the constraint `own`: end-to-end encrypted folders in the own personal space only.
* If the roles come from the identity provider (`PROXY_ROLE_ASSIGNMENT_DRIVER=oidc`), give these users the claim value `opencloudUserE2EE` or `opencloudUserE2EEPersonal` there, in addition to `opencloudUser`. Both roles are the `user` role, so don't give these claim values to guests (`opencloudGuest`): the mappings come before the one for `user-light`, and a guest would get the permissions of a user. The default role mapping of the proxy maps them to `user-e2ee` and `user-e2ee-personal`, prefers `user-e2ee` if a user has both, and skips them while these roles do not exist, so the user gets `user` then instead of being refused. With your own `role_mapping`, add the mappings for `user-e2ee` and `user-e2ee-personal`, in this order, before the one for `user`. The proxy replaces a role that was changed in the Web UI on the next request of the user, so add `user.appRoleAssignments` to `FRONTEND_READONLY_USER_ATTRIBUTES` to show the role as read-only.

Users without the permission cannot create end-to-end encrypted folders or spaces, and cannot set up a folder that has none yet. They keep using the existing ones. OpenCloud Web reads the permissions of a user at login, so a change takes effect there with the next login.

Setting `SETTINGS_E2EE_FOR_USERS` back to `true` gives the permission back to `user` and `user-light`. The roles `user-e2ee` and `user-e2ee-personal` stay, as roles are not deleted, but they are no longer updated when a new version changes the `user` role. So assign their users the `user` role again, and with roles from the identity provider, remove the claim values `opencloudUserE2EE` and `opencloudUserE2EEPersonal` there: as long as a user has one of them, the proxy keeps assigning that role.

### End-to-End Encryption With Custom Roles

`SETTINGS_E2EE_FOR_USERS` only changes the default roles. If `SETTINGS_BUNDLES_PATH` is set, the roles come from that file only, and only the roles in it that hold the permission allow end-to-end encryption. A role cannot take the permission away from a user who keeps another role that holds it. These commands start such a file from the current roles, with the permission removed from the `user` and `user-light` roles:

```bash
curl -X POST -u admin:<password> -H 'Content-Type: application/json' -d '{}' \
  https://<your-host>/api/v0/settings/bundles-list | jq '.bundles' > profile.json
curl -X POST -u admin:<password> -H 'Content-Type: application/json' -d '{}' \
  https://<your-host>/api/v0/settings/roles-list | jq '.bundles' > roles.json
jq -s '.[0] + [.[1][] | if .name == "user" or .name == "user-light"
  then .settings |= map(select(.name != "Vaults.Create")) else . end]' \
  profile.json roles.json > opencloud-roles.json
```

Basic authentication needs `PROXY_ENABLE_BASIC_AUTH=true`; otherwise send an admin's access token with `-H 'Authorization: Bearer <token>'` instead of `-u`. Then set `SETTINGS_BUNDLES_PATH` to `opencloud-roles.json` and restart OpenCloud. The roles in the file replace the stored roles with the same ID, on an existing installation as well. Keep the `profile` bundle in the file: on the first start with `SETTINGS_BUNDLES_PATH`, only the bundles in the file are created, and without it users cannot set their language and notifications.

The default roles that an earlier start stored stay as they are when they are not in the file. After an upgrade from a version without the permission, no role in such a file holds it, so OpenCloud Web offers end-to-end encryption to nobody, not even to admins. To keep it available, add the permission to the roles in that file, and add the default roles with the permission to that file if it does not contain them.

### Existing End-to-End Encrypted Folders and Spaces

Existing end-to-end encrypted folders and spaces stay usable for everybody who has access to them. The permission controls creating new ones, which includes setting the first password of an end-to-end encrypted folder that has none yet.

To find existing end-to-end encrypted spaces, list all project spaces with their members as an admin, with `GET /graph/v1beta1/drives?$filter=driveType eq project&$expand=root($expand=permissions)`. End-to-end encrypted spaces carry the content type `application/vnd.opencloud.vault` in `@libre.graph.contentType`, and `root.permissions` lists the members of each space, users and groups, with their roles.

The server keeps no list of end-to-end encrypted folders, and admins cannot list the folders of spaces they are not a member of, personal spaces included. With the [audit log](../audit/README.md) enabled, its records show who created such a folder:

* `opencloud.folder.create` for a folder created with a name ending in `.vault`, in `target.name` and `target.path`. Copies of folders and uploaded folder trees create their folders this way too.
* `opencloud.folder.rename` and `opencloud.folder.move` for a folder that got such a name, in `change.after.path`; `target.name` is the name before.

A folder that was restored from the trash bin under a new name, and folders created before the audit log was enabled, are not covered.

### What the Server Enforces

* The graph service refuses to create a space with the content type `application/vnd.opencloud.vault`, or to set that content type on a space that does not have it yet, if the user does not hold the permission with the constraint `all`.
* Only project spaces can become end-to-end encrypted. The graph service refuses that content type for any other space, like a personal space, also for admins.
* The graph service stores that content type in this spelling when it sets it, also when a client sent it in another case or with parameters. Values stored before are kept until the content type is set again.
* Removing that content type from a space is not restricted, everybody who may manage the space can do it. The content stays encrypted, but the clients no longer treat the space as end-to-end encrypted.
* An end-to-end encrypted folder is an ordinary folder for the server, so for folders the permission only decides what the clients offer.
* The permission does not keep users from uploading content they encrypted themselves, with any tool. It is not a replacement for policies on what users may store.

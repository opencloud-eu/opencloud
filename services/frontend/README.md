# Frontend

The frontend service translates various OpenCloud related HTTP APIs to CS3 requests.

## Endpoints Overview

Currently, the frontend service handles requests for three functionalities, which are `appprovider`, `archiver`, `datagateway` and `ocs`.

### appprovider

The appprovider endpoint, by default `/app`, forwards HTTP requests to the CS3 [App Registry API](https://cs3org.github.io/cs3apis/#cs3.app.registry.v1beta1.RegistryAPI)

### archiver

The archiver endpoint, by default `/archiver`, implements zip and tar download for collections of files. It will internally use the CS3 API to initiate downloads and then stream the individual files as part of a compressed file.

### datagateway

The datagateway endpoint, by default `/data`, forwards file up- and download requests to the correct CS3 data provider. OpenCloud starts a dataprovider as part of the storage-* services. The routing happens based on the JWT that was created by a storage provider in response to an `InitiateFileDownload` or `InitiateFileUpload` request.

### ocs

The ocs endpoint, by default `/ocs`, implements the Open Collaboration Services API by translating it into CS3 API requests. It can handle users, groups, capabilities and also implements the files sharing functionality on top of CS3. The `/ocs/v[12].php/cloud/user/signing-key` is currently handled by the dedicated [ocs](https://github.com/opencloud-eu/opencloud/tree/main/services/ocs) service.

#### Event Handler

As of now, the `frontend` service does not contain any event handlers. It only connects to the event system, see `FRONTEND_EVENTS_ENDPOINT`, when the audit log is enabled: the archiver records every archive download in the audit stream, see the [audit](https://github.com/opencloud-eu/opencloud/tree/main/services/audit) service.

### Sharing

Aggregating share information is one of the most time consuming operations in OpenCloud. The service fetches a list of either received or created shares and has to stat every resource individually. While stats are fast, the default behavior scales linearly with the number of shares.

To save network trips the sharing implementation can cache the stat requests with an in-memory cache or in nats. It will shorten the response time by the network round-trip overhead at the cost of the API only eventually being updated.

Setting `FRONTEND_OCS_RESOURCE_INFO_CACHE_TTL=60` (deprecated) would cache the stat info for 60 seconds. Increasing this value makes sense for large deployments with thousands of active users that keep the cache up to date. Low frequency usage scenarios should not expect a noticeable improvement.

## Typed Custom Properties

The WebDAV endpoints store custom properties set with `PROPPATCH` as strings. A client can declare the type of a value with the `xsi:type` attribute as described in [RFC 4316](https://www.rfc-editor.org/rfc/rfc4316). The type is stored with the value, the response to the `PROPPATCH` echoes it and a `PROPFIND` returns it. A property without `xsi:type` is a string.

| `xsi:type`                                                | Value                                                                              |
|-----------------------------------------------------------|------------------------------------------------------------------------------------|
| `xs:string`                                               | Text, the same as no type.                                                         |
| `xs:boolean`                                              | `true` or `false`.                                                                 |
| `xs:long`, `xs:int`, `xs:short`, `xs:byte`                | A whole number of 64, 32, 16 or 8 bits.                                            |
| `xs:unsignedByte`                                         | A whole number from 0 to 255.                                                      |
| `xs:double`, `xs:float`                                   | A number, also `INF`, `-INF` and `NaN`.                                            |
| `xs:decimal`                                              | A number with any number of digits, without an exponent.                           |
| `xs:dateTime`                                             | A date and time with a time zone, for example `2026-12-28T10:00:00Z`.              |
| `xs:date`                                                 | A date without a time zone, for example `2026-12-28`.                              |
| `xs:time`                                                 | A time of the day without a time zone, for example `10:00:00`.                     |
| `xs:duration`                                             | A duration in days, hours, minutes and seconds, for example `P1DT2H`.              |
| `xs:base64Binary`                                         | Bytes in base64.                                                                   |
| `oc:list`                                                 | One `oc:item` element for each value.                                              |
| `oc:geoCoordinates`                                       | An `oc:latitude`, an `oc:longitude` and an optional `oc:altitude` element.         |

These are the types of [XML Schema](https://www.w3.org/TR/xmlschema-2/#built-in-datatypes) that OData has as well, so that a value keeps its type in every API. A value comes back with the type it was written with. Whole numbers, floating point numbers, booleans and bytes come back in one spelling: `+5` is returned as `5`, `1E3` as `1000`, the boolean `1` as `true`. A decimal keeps its digits after the point, a date and time its time zone.

Any other type is rejected. Only `oc:list` and `oc:geoCoordinates` have elements in their value.

`xs` is the namespace `http://www.w3.org/2001/XMLSchema`, `xsi` is `http://www.w3.org/2001/XMLSchema-instance` and `oc` is `http://owncloud.org/ns`. Any prefix can be bound to them.

The items of a list are strings, or they carry one of the `xs` types in an `xsi:type` attribute of their own. All items of a list have the same type, a list can't hold lists or positions. The latitude of a position is between -90 and 90, its longitude between -180 and 180.

```xml
<d:propertyupdate xmlns:d="DAV:" xmlns:x="https://example.org/ns"
    xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance"
    xmlns:xs="http://www.w3.org/2001/XMLSchema"
    xmlns:oc="http://owncloud.org/ns">
  <d:set>
    <d:prop>
      <x:priority xsi:type="xs:long">5</x:priority>
      <x:scores xsi:type="oc:list">
        <oc:item xsi:type="xs:long">1</oc:item>
        <oc:item xsi:type="xs:long">2</oc:item>
      </x:scores>
      <x:place xsi:type="oc:geoCoordinates">
        <oc:latitude>52.5</oc:latitude>
        <oc:longitude>13.4</oc:longitude>
      </x:place>
    </d:prop>
  </d:set>
</d:propertyupdate>
```

A request with an unknown type or with a value that doesn't fit its type changes nothing. Its response lists the property with the status `422 Unprocessable Entity` and the other properties of the request with `424 Failed Dependency`.

Setting a property again without `xsi:type` makes it a string.

## Scalability

While the frontend service does not persist any data, it does cache information about files and filesystem (`Stat()`) responses and user information. Therefore, multiple instances of this service can be spawned in a bigger deployment like when using container orchestration with Kubernetes, when configuring `FRONTEND_OCS_RESOURCE_INFO_CACHE_STORE` (deprecated) and the related config options.

## Define Read-Only Attributes

A lot of user management is made via the standardized libregraph API. Depending on how the system is configured, there might be some user attributes that an OpenCloud instance admin can't change because of properties coming from an external LDAP server, or similar. This can be the case when the OpenCloud admin is not the LDAP admin. To ease life for admins, there are hints as capabilites telling the frontend which attributes are read-only to enable a different optical representation like being grayed out. To configure these hints, use the environment variable `FRONTEND_READONLY_USER_ATTRIBUTES`, which takes a comma separated list of attributes, see the envvar for supported values.

You can find more details regarding available attributes at the [libre-graph-api openapi-spec](https://github.com/opencloud-eu/libre-graph-api/blob/main/api/openapi-spec/v1.0.yaml) and on [docs.opencloud.eu](https://docs.opencloud.eu/swagger/libre-graph-api/).

## Caching

The `frontend` service can use a configured store via `FRONTEND_OCS_STAT_CACHE_STORE` (deprecated). Possible stores are:
  -   `memory`: Basic in-memory store and the default.
  -   `nats-js-kv`: Stores data using key-value-store feature of [nats jetstream](https://docs.nats.io/nats-concepts/jetstream/key-value-store)
  -   `noop`: Stores nothing. Useful for testing. Not recommended in production environments.

Other store types may work but are not supported currently.

Note: The service can only be scaled if not using `memory` store and the stores are configured identically over all instances!

Note that if you have used one of the deprecated stores, you should reconfigure to one of the supported ones as the deprecated stores will be removed in a later version.

Store specific notes:
  -   When using `nats-js-kv` it is recommended to set `OC_CACHE_STORE_NODES` to the same value as `OC_EVENTS_ENDPOINT`. That way the cache uses the same nats instance as the event bus.
  -   When using the `nats-js-kv` store, it is possible to set `OC_CACHE_DISABLE_PERSISTENCE` to instruct nats to not persist cache data on disc.

## Passwords

### The Password Policy

Note that the password policy currently impacts only **public link password validation**.

In OpenCloud, the password policy is always enabled because the max-length restriction is always applying and should be taken into account by the clients.

With the password policy, mandatory criteria for the password can be defined via the environment variables listed below.

Generally, a password can contain any UTF-8 characters, however some characters are regarded as special since they are not used in ordinary texts. Which characters should be treated as special is defined by "The OWASP® Foundation" [password-special-characters](https://owasp.org/www-community/password-special-characters) (between double quotes): ```" !"#$%&'()*+,-./:;<=>?@[\]^_`{|}~"```

The validation against the banned passwords list can be configured via a text file with words separated by new lines. If a user tries to set a password listed in the banned passwords list, the password can not be used (is invalid) even if the other mandatory criteria are passed. The admin can define the path of the banned passwords list file. If the file doesn't exist in a location, OpenCloud tries to load a file from the `OC_CONFIG_DIR/OC_PASSWORD_POLICY_BANNED_PASSWORDS_LIST`. An option will be enabled when the file has been loaded successfully.

Following environment variables can be set to define the password policy behaviour:

-   `OC_PASSWORD_POLICY_DISABLED`
Disable the password policy
-   `OC_PASSWORD_POLICY_MIN_CHARACTERS`
Define the minimum password length.
-   `OC_PASSWORD_POLICY_MIN_LOWERCASE_CHARACTERS`
Define the minimum number of uppercase letters.
-   `OC_PASSWORD_POLICY_MIN_UPPERCASE_CHARACTERS`
Define the minimum number of lowercase letters.
-   `OC_PASSWORD_POLICY_MIN_DIGITS`
Define the minimum number of digits.
-   `OC_PASSWORD_POLICY_MIN_SPECIAL_CHARACTERS`
Define the minimum number of special characters.
-   `OC_PASSWORD_POLICY_BANNED_PASSWORDS_LIST`
Path to the 'banned passwords list' file.

These variables are global OpenCloud variables because they are used not only in the frontend service, but also in the sharing service.

Note that a password can have a maximum length of **72 bytes**. Depending on the alphabet used, a character is encoded by 1 to 4 bytes, defining the maximum length of a password indirectly. While US-ASCII will only need one byte, Latin alphabets and also Greek or Cyrillic ones need two bytes. Three bytes are needed for characters in Chinese, Japanese and Korean etc.

### The Password Policy Capability

The capabilities endpoint (e.g. https://cloud.opencloud.test/ocs/v1.php/cloud/capabilities?format=json) gives you following capabilities which are relevant for the password policy:

```json
{
  "ocs": {
    "data": {
      "capabilities": {
        "password_policy": {
          "min_characters": 10,
          "max_characters": 72,
          "min_lowercase_characters": 1,
          "min_uppercase_characters": 2,
          "min_digits": 1,
          "min_special_characters": 1
        }
      }
    }
  }
}
```

### Password Enforcement for all Public Links

For public accessible shares, independent if read only or writable, a password is enforced. To change this requirement, set the following environment variable to `false`:

`OC_SHARING_PUBLIC_SHARE_MUST_HAVE_PASSWORD`

### Password Enforcement for Writeable Public Links

For public accessible writable shares, a password can be enforced. To change the current setting, set the following environment variable to `true`:

`OC_SHARING_PUBLIC_WRITEABLE_SHARE_MUST_HAVE_PASSWORD`

Note that changing this environment variable only makes sense if\
`OC_SHARING_PUBLIC_SHARE_MUST_HAVE_PASSWORD`\
is set to `false`.

## Server Managed Spaces

The `frontend` service can announce that the membership of spaces is managed by the server instead of by users. To enable this, set the following environment variable to `true`:

`OC_CLAIM_MANAGED_SPACES_ENABLED`

When enabled, the `spaces` capability contains `server_managed: true`. Clients like the web UI evaluate this capability and block adding or removing users to or from spaces.

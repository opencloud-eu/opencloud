# Proxy

The proxy service is an API-Gateway for the OpenCloud microservices. Every HTTP request goes through this service. Authentication, logging and other preprocessing of requests also happens here. Mechanisms like request rate limiting or intrusion prevention are **not** included in the proxy service and must be setup in front like with an external reverse proxy.

The proxy service is the only service communicating to the outside and needs therefore usual protections against DDOS, Slow Loris or other attack vectors. All other services are not exposed to the outside, but also need protective measures when it comes to distributed setups like when using container orchestration over various physical servers.

## Authentication

The following request authentication schemes are implemented:

-   Basic Auth (Only use in development, **never in production** setups!)
-   OpenID Connect
-   Signed URL
-   Public Share Token

### Client certificate for the OIDC provider

If your identity provider requires mutual TLS, configure the OpenCloud proxy with the paths to its PEM client certificate and matching private key.

```console
PROXY_OIDC_CLIENT_CERTIFICATE_FILE=/run/secrets/issuer/client.crt
PROXY_OIDC_CLIENT_KEY_FILE=/run/secrets/issuer/client.key
PROXY_OIDC_INSECURE=false
```

The provider must trust the client certificate. OpenCloud verifies the HTTPS provider using its existing trust roots. Restart the proxy after rotating either file. Leave both paths unset to retain the default connection settings.

The proxy presents the certificate only to the configured issuer's HTTPS origin, including its port. In this mode it does not follow redirects or send user tokens to another origin. It can still fetch public signing keys from a separate HTTPS origin without presenting the client certificate. An HTTPS forward proxy is unsupported for the credentialed connection.

### OIDC Access Token Audiences

For production deployments, **enable audience validation** so that OpenCloud only
accepts access tokens intended for it. This is especially relevant when the same
identity provider serves several applications: without this check, an otherwise
valid token issued for another application can also be accepted by OpenCloud.

Set the allowed audiences as a comma-separated environment variable:

```console
PROXY_OIDC_AUDIENCES=opencloud,opencloud-api
PROXY_OIDC_ACCESS_TOKEN_VERIFY_METHOD=jwt
```

Alternatively, configure the list in `proxy.yaml`:

```yaml
oidc:
  audiences:
    - opencloud
    - opencloud-api
  access_token_verify_method: jwt
```

These audience values are examples. Configure your identity provider to include
the intended OpenCloud resource audience in the **access tokens** issued to all
relevant clients, including web, desktop and mobile clients. Adding an audience
only to an ID token or a Userinfo response does not satisfy this check.

The built-in IDP sets the access token's `aud` to the client ID of the
authenticated client. It does not support configuring a separate resource
audience. When using this IDP, list the client IDs of all OpenCloud clients you
use in `PROXY_OIDC_AUDIENCES`, including web, desktop and mobile clients. Setting
this proxy option does not change the tokens issued by the IDP.

For other IDPs, please refer to their documentation for proper support for the `aud` claim. For Keycloak see e.g.: [Keycloak's audience support documentation](https://www.keycloak.org/docs/latest/server_admin/#audience-support)

An access token must contain at least one exactly matching, case-sensitive value
in its `aud` claim. Both strings, such as `"aud": "opencloud"`, and arrays, such as
`"aud": ["another-api", "opencloud"]`, are supported. Tokens with missing, empty,
malformed or exclusively nonmatching audiences receive HTTP 401 on protected
routes. Configured audiences require JWT verification; combining a nonempty list
with `access_token_verify_method: none` prevents startup. List entries must not be
empty or consist only of whitespace.

The default list is empty, which disables audience validation to preserve
compatibility with existing identity provider configurations. An explicitly empty
`PROXY_OIDC_AUDIENCES` overrides any YAML list and disables the check; `audiences: []`
does the same in YAML. When OIDC is active, JWT verification is enabled and the
audience check is disabled, the proxy logs one startup warning, subject to the
configured log level. No audience warning is logged when
`access_token_verify_method` is `none`.

Restart the proxy after changing the configuration and apply the same policy to
all proxy instances. The signed access token, including its audience when
configured, is verified on a Userinfo cache miss. Cache hits reuse the cached
claims without verifying the token again or requesting Userinfo. Existing entries
in a shared or persistent cache can remain valid under the previous audience
configuration until they expire. Clear the Userinfo cache after updating all
proxy instances if the new policy must take effect immediately.

The disabled default is a compatibility decision. It does not relax the
[audience validation requirement in RFC 9068, Section 4](https://www.rfc-editor.org/rfc/rfc9068.html#name-validating-jwt-access-token):
a resource server following that JWT access token profile must reject tokens
whose audience does not identify the resource server.

### OIDC Claim Settings

The settings that select a value from the claims of the OIDC token are JMESPath
expressions: `PROXY_USER_OIDC_CLAIM`, `PROXY_TENANT_OIDC_CLAIM`,
`PROXY_ROLE_ASSIGNMENT_OIDC_CLAIM`, `PROXY_CLAIM_MANAGED_SPACES_CLAIMNAME` and the
`PROXY_AUTOPROVISION_CLAIM_*` settings.

* Simple claim names such as `roles` or `preferred_username` work as they are.
* Use dots for nested claims, e.g. `realm_access.roles`.
* Quote claim names with other characters than letters, digits and underscores, e.g.
  `resource_access."opencloud-web".roles`, `"cognito:groups"` or `"sub.roles"`.
* Expressions can select values that a path cannot reach, e.g. the roles of the tenant
  from the organization claim of Keycloak:
  `items(organization)[?[0] == $.tenant] | [0][1].resource_access."opencloud-api".roles`

A claim whose name equals the whole setting is found first, as in earlier releases. For
example, `identity.username` selects a claim named `identity.username` if the token has
one, and the claim `username` nested in `identity` otherwise.

Settings in the claim path syntax of earlier releases keep working. If a setting is no
valid JMESPath or contains arithmetic, the proxy reads it as claim names separated by
dots, with `\.` for a dot within a name. JMESPath reads an unquoted hyphen as a
subtraction, so this also covers paths like `resource_access.opencloud-web.roles`. The
proxy then logs a warning at startup with the equivalent JMESPath expression, here
`"resource_access"."opencloud-web"."roles"`. This syntax is deprecated and will be
removed in a future release, replace such settings with the expression from the warning.

The proxy refuses to start if a required claim setting is empty.

The proxy uses the [JMESPath Community Go implementation](https://github.com/jmespath-community/go-jmespath).
The [JMESPath Community specification](https://jmespath.site/specification/latest/)
includes features such as `$` for the root JSON object. Expressions using these
features may not work in tools that follow the original JMESPath specification.

## Configuring Routes

The proxy handles routing to all endpoints that OpenCloud offers. The currently availabe default routes can be found [in the code](https://github.com/opencloud-eu/opencloud/blob/main/services/proxy/pkg/config/defaults/defaultconfig.go). Changing or adding routes can be necessary when writing own OpenCloud extensions.

Due to the complexity when defining routes, these can only be defined in the yaml file but not via environment variables.

For _overwriting_ default routes, use the following yaml example:

```yaml
policies:
  - name: opencloud
    routes:
      - endpoint: /
        service: eu.opencloud.web.web
      - endpoint: /dav/
        service: eu.opencloud.web.frontend
```

For adding _additional_ routes to the default routes use:

```yaml
additional_policies:
  - name: opencloud
    routes:
      - endpoint: /custom/endpoint
        service: eu.opencloud.custom.custom
```

A route has the following configurable parameters:

```yaml
endpoint: ""       # the url that should be routed
service: ""        # the service the url should be routed to
unprotected: false # with false (default), calling the endpoint requires authorization.
                   # with true, anyone can call the endpoint without authorisation.
```

## Automatic User and Group Provisioning

When using an external OpenID Connect IDP, the proxy can be configured to automatically provision
users upon their first login.

### Prequisites

A number of prerequisites must be met for automatic user provisioning to work:

* OpenCloud must be configured to use an external OpenID Connect IDP
* The `graph` service must be configured to allow updating users and groups
  (`GRAPH_LDAP_SERVER_WRITE_ENABLED`).
* One of the claim values returned by the IDP as part of the userinfo response
  or the access token must be unique and stable for the user. I.e. the value
  must not change for the whole lifetime of the user. This claim is configured
  via the `PROXY_USER_OIDC_CLAIM` environment variable (see below). A natural
  choice would e.g. be the `sub` claim which is guaranteed to be unique and
  stable per IDP. If a claim like `email` or `preferred_username` is used, you
  have to ensure that the user's email address or username never changes.

### Configuration

To enable automatic user provisioning, the following environment variables must
be set for the proxy service:

The `PROXY_AUTOPROVISION_CLAIM_*` settings are JMESPath expressions evaluated
against the OIDC claims, see [OIDC Claim Settings](#oidc-claim-settings).

* `PROXY_AUTOPROVISION_ACCOUNTS`\
Set to `true` to enable automatic user provisioning.
* `PROXY_AUTOPROVISION_CLAIM_USERNAME`\
An expression that returns the OpenCloud username as a string. Defaults to `preferred_username`.
Can also be set to e.g. `sub` to guarantee a unique and stable username.
* `PROXY_AUTOPROVISION_CLAIM_EMAIL`\
An expression that returns the optional email address as a string. Defaults to `email`.
* `PROXY_AUTOPROVISION_CLAIM_DISPLAYNAME`\
An expression that returns the display name as a string. Defaults to `name`.
* `PROXY_AUTOPROVISION_CLAIM_GROUPS`\
An expression that returns an array of group names, for example `organization.groups[].name`.
Defaults to `groups`.
* `PROXY_USER_OIDC_CLAIM`\
When resolving an authenticated OIDC user, this JMESPath expression is evaluated
against the token claims to extract the user identifier used to look up the user
in the users service, see [OIDC Claim Settings](#oidc-claim-settings). Simple claim
names such as `sub`, `email` or `preferred_username` work as-is. The same expression
is used to identify the user during back-channel logout. For autoprovisioning,
this is usually the same expression as `PROXY_AUTOPROVISION_CLAIM_USERNAME`.
* `PROXY_USER_CS3_CLAIM`\
This is the name of the user attribute in OpenCloud that is used to lookup the user by the
value of the `PROXY_USER_OIDC_CLAIM`. For auto provisioning setups this usually
needs to be set to `username`.

### How it Works

When a user logs into OpenCloud for the first time, the proxy
checks if that user already exists. This is done by querying the `users` service for users,
where the attribute set in `PROXY_USER_CS3_CLAIM` matches the value of the OIDC
claim configured in `PROXY_USER_OIDC_CLAIM`.

If the user does not exist, the proxy will create a new user via the `graph`
service using the claim values configured in
`PROXY_AUTOPROVISION_CLAIM_USERNAME`, `PROXY_AUTOPROVISION_CLAIM_EMAIL` and
`PROXY_AUTOPROVISION_CLAIM_DISPLAYNAME`.

If the user does already exist, the proxy checks if the displayname has changed
and updates that accordingly via `graph` service.

Unless the claim configured via `PROXY_AUTOPROVISION_CLAIM_EMAIL` is the same
as the one set via `PROXY_USER_OIDC_CLAIM` the proxy will also check if the
email address has changed and update that as well.

Next, the proxy syncs group memberships with the group names returned by
`PROXY_AUTOPROVISION_CLAIM_GROUPS`. It adds the user to groups in the result and
removes the user from all other groups. It ignores non-string array elements.
A missing claim or a result that is not an array is treated as an empty group
list, removing existing memberships. If evaluating the expression returns an
error, group sync stops before modifying memberships.
Groups that do not exist in the external IDP yet will be created. Note: This can be a
somewhat costly operation, especially if the user is a member of a large number of
groups. If the group memberships of a user are changed in the IDP after the
first login, it can take up to 5 minutes until the changes are reflected in OpenCloud.

When `PROXY_AUTOPROVISION_CLAIM_GROUPS` is set to an empty string, group
memberships are not synced at all.

### Claim Updates

OpenID Connect (OIDC) scopes are used by an application during authentication to authorize access to a user's detail, like name, email or picture information. A scope can also contain among other things groups, roles, and permissions data. Each scope returns a set of attributes, which are called claims. The scopes an application requests, depends on which  attributes the application needs. Once the user authorizes the requested scopes, the claims are returned in a token.

These issued JWT tokens are immutable and integrity-protected. Which means, any change in the source requires issuing a new token containing updated claims. On the other hand side, there is no active synchronisation process between the identity provider (IDP) who issues the token and OpenCloud. The earliest possible time that OpenCloud will notice changes is, when the current access token has expired and a new access token is issued by the IDP, or the user logs out and relogs in.

**NOTES**

* For resource optimisation, OpenCloud skips any checks and updates on groupmemberships, if the last update happened less than 5min ago.

* OpenCloud can't differentiate between a group being renamed in the IDP and users being reassigned to a different group.

* OpenCloud does not get aware when a group is being deleted in the IDP, a new claim will not hold any information from the deleted group. OpenCloud does not track a claim history to compare.

#### Impacts

For shares or space memberships based on groups, a renamed or deleted group will impact accessing the resource:

* There is no user notification about the inability accessing the resource.
* The user will only experience rejected access.
* This also applies for connected apps like the Desktop, iOS or Android app!

To give access for rejected users on a resource, one with rights to share must update the group information.

## Automatic Quota Assignments

It is possible to automatically assign a specific quota to new users depending on their role.
To do this, you need to configure a mapping between roles defined by their ID and the quota in bytes.
The assignment can only be done via a `yaml` configuration and not via environment variables.
See the following `proxy.yaml` config snippet for a configuration example.

```yaml
role_quotas:
    <role ID1>: <quota1>
    <role ID2>: <quota2>
```

## Automatic Role Assignments

When users login, they do automatically get a role assigned. The automatic role assignment can be
configured in different ways. The `PROXY_ROLE_ASSIGNMENT_DRIVER` environment variable (or the `driver`
setting in the `role_assignment` section of the configuration file select which mechanism to use for
the automatic role assignment.

When set to `default`, all users which do not have a role assigned at the time for the first login will
get the role 'user' assigned. (This is also the default behavior if `PROXY_ROLE_ASSIGNMENT_DRIVER`
is unset.

When `PROXY_ROLE_ASSIGNMENT_DRIVER` is set to `oidc` the role assignment for a user will happen
based on the values of an OIDC claim of that user. The claim to use is configured via
`PROXY_ROLE_ASSIGNMENT_OIDC_CLAIM`, which accepts a JMESPath expression evaluated against
the token claims, see [OIDC Claim Settings](#oidc-claim-settings). For example,
`realm_access.roles` reads the realm roles of Keycloak and `resource_access."opencloud-web".roles`
the roles of the client `opencloud-web`. The claim value may
be a single string or an array of strings. It is also possible to define a mapping of
claim values to role names defined in OpenCloud via a `yaml` configuration. See the
following `proxy.yaml` snippet for an example.

```yaml
role_assignment:
    driver: oidc
    oidc_role_mapper:
        role_claim: opencloudRoles
        role_mapping:
            - role_name: admin
              claim_value: myAdminRole
            - role_name: spaceadmin
              claim_value: mySpaceAdminRole
            - role_name: user
              claim_value: myUserRole
            - role_name: user-light
              claim_value: myGuestRole
```

This would assign the role `admin` to users with the value `myAdminRole` in the claim `opencloudRoles`.
The role `user` to users with the values `myUserRole` in the claims `opencloudRoles` and so on.

Claim values that are not mapped to a specific OpenCloud role will be ignored.

Note: An OpenCloud user can only have a single role assigned. If the configured
`role_mapping` and a user's claim values result in multiple possible roles for a user, the order in
which the role mappings are defined in the configuration is important. The first role in the
`role_mappings` where the `claim_value` matches a value from the user's roles claim will be assigned
to the user. So if e.g. a user's `opencloudRoles` claim has the values `myUserRole` and
`mySpaceAdminRole` that user will get the OpenCloud role `spaceadmin` assigned (because `spaceadmin`
appears before `user` in the above sample configuration).

If a user's claim values don't match any of the configured role mappings an error will be logged and
the user will not be able to login.

#### Regular Expressions as Claim Values

By default, a `claim_value` must be equal to a value of the claim. To map several claim values to one role, set
`PROXY_ROLE_ASSIGNMENT_OIDC_CLAIM_VALUE_REGEXP` (or `claim_value_regexp` in the configuration file) to `true`. Every
`claim_value` is then a regular expression that must match the whole value of the claim, so `^` and `$` aren't needed.
Characters with a special meaning, like the `.` in `admin.prod`, must be escaped to match literally. The proxy doesn't
start if one of the expressions is invalid.

```yaml
role_assignment:
    driver: oidc
    oidc_role_mapper:
        role_claim: opencloudRoles
        claim_value_regexp: true
        role_mapping:
            - role_name: admin
              claim_value: staff-admin
            - role_name: user
              claim_value: staff-.*
```

The first matching mapping wins here too: put specific values first and broad patterns last. If `staff-.*` came first
in this example, users with the value `staff-admin` would get the role `user`.

The default `role_claim` (or `PROXY_ROLE_ASSIGNMENT_OIDC_CLAIM`) is `roles`. The default `role_mapping` is:

```yaml
- role_name: admin
  claim_value: opencloudAdmin
- role_name: spaceadmin
  claim_value: opencloudSpaceAdmin
- role_name: user
  claim_value: opencloudUser
- role_name: user-light
  claim_value: opencloudcloudGuest
```

## Claim Managed Spaces

The proxy can manage the members of project spaces through an OpenID Connect claim, for example when the identity provider already knows which users belong to which space.

To enable it, set `OC_CLAIM_MANAGED_SPACES_ENABLED` to `true`. The `frontend` service reads the same variable and then tells clients like the web UI that space memberships are managed by the server, so that they block adding and removing members.

The following settings say how to read the claim:

- `PROXY_CLAIM_MANAGED_SPACES_CLAIMNAME`: the claim, as a JMESPath expression, see [OIDC Claim Settings](#oidc-claim-settings). Its value must be an array of strings or a single string.
- `PROXY_CLAIM_MANAGED_SPACES_REGEXP`: a regular expression with exactly two capture groups. The first one extracts the space ID, the second one the role. The space ID is the part of the drive ID after the `$`. Values that don't match are ignored.
- `PROXY_CLAIM_MANAGED_SPACES_MAPPING`: an optional mapping of the role names in the claim to OpenCloud space roles, for example `read:spaceviewer,write:spaceeditor,admin:manager`. Without a mapping, the claim must contain OpenCloud space roles, values with another role are ignored. With a mapping, values with a role that isn't in the mapping are ignored.

The OpenCloud space roles are `spaceviewer`, `spaceviewer-with-versions`, `spaceeditor`, `spaceeditor-without-versions`, `spaceeditor-without-trashbin`, `spaceeditor-without-versions-without-trashbin` and `manager`.

The proxy checks these settings at startup and doesn't start if they are invalid. Claim managed spaces don't support multi-tenancy: the proxy doesn't start if `OC_MULTI_TENANT_ENABLED` is set as well. See the following `proxy.yaml` snippet for an example:

```yaml
claim_space_management:
  enabled: true
  claim: entitlements
  regexp: "^urn:example:spaces:([a-z0-9-]+):([a-z]+)$"
  mapping:
    - read:spaceviewer
    - write:spaceeditor
    - admin:manager
```

### How it Works

When a user who signed in with OpenID Connect sends a request, the proxy compares the user's memberships in all project spaces with the claim, using the service account. It

- adds the user to each space that the claim names, with the role from the claim,
- changes the role of the user in a space if it differs from the claim, and
- removes the user from each project space that the claim doesn't name.

If the claim names a space more than once, the role with the most permissions is used, whatever the order of the values. Between roles with equally many permissions, the one whose name comes last in the alphabet is used. A missing claim counts as empty, so the user is removed from all project spaces and the proxy logs a warning. Make sure that the identity provider adds the claim to the tokens of all clients. If the claim is neither an array nor a string, or if evaluating the expression fails, the memberships don't change.

The result is kept for 5 minutes per user. A change of the claim takes effect with the next request of the user. A change of a membership made in another way is reverted within 5 minutes, with the next request of the user. If a request to the gateway fails, the next request of the user tries again.

Requests without OpenID Connect claims don't change memberships: signed URLs, app tokens and public links. Requests with basic authentication (`PROXY_ENABLE_BASIC_AUTH`) don't change memberships either.

### Impacts

When enabled, the claim is the only source of the user memberships of project spaces:

- Users who were added to a project space in another way lose their membership unless the claim names the space. This includes memberships that existed before the feature was enabled.
- A user who creates a project space becomes its manager, but loses that membership within 5 minutes unless the claim names the new space. This also applies to the last manager, so the space can end up without one. To keep the membership, add the new space to the claim in the identity provider.
- Group memberships of project spaces aren't changed.
- Memberships of a user only change when that user sends a request. A user who no longer signs in keeps the memberships they had.

## Recommendations for Production Deployments

In a production deployment, you want to have basic authentication (`PROXY_ENABLE_BASIC_AUTH`) disabled which is the default state. You also want to setup a firewall to only allow requests to the proxy service or the reverse proxy if you have one. Requests to the other services should be blocked by the firewall.

Configure `PROXY_OIDC_AUDIENCES` as described in [OIDC Access Token Audiences](#oidc-access-token-audiences).
Enabling this check is strongly recommended for production deployments.

Check `PROXY_TRUSTED_PROXIES` as described in [Trusted Reverse Proxies](#trusted-reverse-proxies) if your reverse proxy is not in a private network.

If a reverse proxy terminates HTTPS in front of OpenCloud, make sure that the `Strict-Transport-Security` header is sent, see [Strict Transport Security](#strict-transport-security).

### Trusted Reverse Proxies

Behind a reverse proxy, the proxy service sees the address of the reverse proxy, the address of the client comes in the `X-Forwarded-For` header. Any client can send this header, so the proxy service only uses it when the request comes from a trusted reverse proxy. The client address is used in the access log and in the audit log.

`PROXY_TRUSTED_PROXIES` takes a list of IP addresses and CIDR ranges. The default trusts the loopback and the private network ranges: `127.0.0.0/8`, `::1/128`, `10.0.0.0/8`, `172.16.0.0/12`, `192.168.0.0/16` and `fc00::/7`. This works for a reverse proxy in the same Docker network or a Kubernetes ingress.

Change the setting in these cases:

- Your reverse proxy reaches OpenCloud from a public address, e.g. Cloudflare, a load balancer of a cloud provider or a proxy on another server. With the default its headers are ignored, every request then has the address of the reverse proxy. Add the addresses of your reverse proxy, for Cloudflare its published IP ranges.
- Clients can reach OpenCloud from a private network without passing your reverse proxy. With the default they can set their address themselves. Set the addresses of your reverse proxies only.

`PROXY_TRUSTED_PROXIES` replaces the default, list the loopback and private ranges again if you still need them.

`X-Forwarded-For` is read from the right: the first address that is not a trusted proxy is the client, addresses a client added in front of it are ignored. If all addresses are trusted, e.g. for a client in your company network, the leftmost one is the client. If your reverse proxy sends the client address in another header, e.g. `X-Real-IP` or `CF-Connecting-IP`, set `PROXY_CLIENT_IP_HEADER`. A request from a trusted proxy without a usable header gets the address of the proxy.

The proxy service passes the client address on to the other services in `X-Forwarded-For` and, if set, in the header from `PROXY_CLIENT_IP_HEADER`.

`OC_TRUSTED_PROXIES` and `OC_CLIENT_IP_HEADER` set both values for the proxy and the collaboration service.

### Strict Transport Security

The [`Strict-Transport-Security` (HSTS)](https://developer.mozilla.org/en-US/docs/Web/HTTP/Reference/Headers/Strict-Transport-Security) header tells browsers to use only HTTPS for OpenCloud and its subdomains from then on, also when a user types a plain `http://` address or follows such a link. The proxy service sends it as `max-age=315360000; includeSubDomains; preload`. By default, it only sends it on responses to HTTPS requests: the standard, [RFC 6797](https://www.rfc-editor.org/rfc/rfc6797), says that servers must not send it over plain HTTP ([section 7.2](https://www.rfc-editor.org/rfc/rfc6797#section-7.2)), and that browsers must ignore it there ([section 8.1](https://www.rfc-editor.org/rfc/rfc6797#section-8.1)).

Behind a reverse proxy that terminates HTTPS, with `PROXY_TLS=false`, the proxy service only receives plain HTTP requests from the reverse proxy and therefore never sends the header. There are two ways to send it anyway:

-   Set `PROXY_FORCE_STRICT_TRANSPORT_SECURITY=true`: the proxy service then sends the header on every response, and the reverse proxy passes it on to the browser over HTTPS. A client that reaches the proxy service directly over plain HTTP gets the header too, which does no harm: browsers ignore it there.
-   Let the reverse proxy add the header itself, e.g. with `add_header Strict-Transport-Security "max-age=315360000; includeSubDomains; preload" always;` in nginx. Use this if you need other values than the ones above: the proxy service always sends these.

Use one of them, not both, so that the response doesn't carry the header twice. Some reverse proxies and ingress controllers already send it by default: check yours before you set `PROXY_FORCE_STRICT_TRANSPORT_SECURITY`.

The values of the header have long-lasting effects:

-   `max-age=315360000`: browsers that received the header keep using only HTTPS for ten years, even if you remove the header later.
-   `includeSubDomains`: this applies to all subdomains of the OpenCloud domain too. Make sure that every service on them is reachable over HTTPS.
-   `preload`: the domain agrees to be added to the [HSTS preload list](https://hstspreload.org/) that browsers ship with, so that they use only HTTPS for it even on the first visit. Only a main domain (e.g. `example.com`) can be added, when someone submits it, and only if it sends the header itself: this matters if OpenCloud runs on the main domain rather than on a subdomain like `cloud.example.com`. The list then covers all subdomains of the main domain, including internal ones, and removing a domain from it again is slow.

### Content Security Policy

For OpenCloud, external resources like an IDP (e.g. Keycloak) or when using web office documents or web apps, require defining a CSP. If not defined, the referenced services will not work.

To create a Content Security Policy (CSP), you need to create a yaml file containing the CSP definitions. To activate the settings, reference the file as value in the `PROXY_CSP_CONFIG_FILE_LOCATION` environment variable. The value can also be a comma-separated list, where each element is either a path or a glob pattern, for example `/etc/opencloud/csp.yaml,/web/apps/*/csp.yaml`. In the yaml config, use a yaml list instead. All matching files are merged into the default CSP in the given order, with the matches of a pattern sorted by name. A pattern without matches is ignored, while a path to a file that does not exist prevents the proxy from starting. This allows each web app to ship its own CSP file. Be aware that a pattern like `/web/apps/*/csp.yaml` hands control of the CSP to whoever can write into the matching directories: merging only adds sources, so every file found there can loosen the policy, for example by extending `script-src`. Only use patterns for directories whose content you trust. To replace the default CSP instead of extending it, use `PROXY_CSP_CONFIG_FILE_OVERRIDE_LOCATION`. It accepts the same list syntax, the files are merged with each other in the given order, at least one of them needs to exist, and `PROXY_CSP_CONFIG_FILE_LOCATION` is ignored. For each change, a restart of the OpenCloud deployment or the proxy service is required.

A working example for a CSP can be found in a sub path of the `config` directory of the [opencloud-compose](https://github.com/opencloud-eu/opencloud-compose/tree/main/config) deployment example.

See the [Content Security Policy (CSP) Quick Reference Guide](https://content-security-policy.com) for a description of directives.

## Caching

The `proxy` service can use a configured store via `PROXY_OIDC_USERINFO_CACHE_STORE`. Possible stores are:
  -   `memory`: Basic in-memory store and the default.
  -   `nats-js-kv`: Stores data using key-value-store feature of [nats jetstream](https://docs.nats.io/nats-concepts/jetstream/key-value-store)
  -   `noop`: Stores nothing. Useful for testing. Not recommended in production environments.

Other store types may work but are not supported currently.

Note: The service can only be scaled if not using `memory` store and the stores are configured identically over all instances!

Note that if you have used one of the deprecated stores, you should reconfigure to one of the supported ones as the deprecated stores will be removed in a later version.

Store specific notes:
  -   When using `nats-js-kv` it is recommended to set `OC_CACHE_STORE_NODES` to the same value as `OC_EVENTS_ENDPOINT`. That way the cache uses the same nats instance as the event bus.
  -   When using the `nats-js-kv` store, it is possible to set `OC_CACHE_DISABLE_PERSISTENCE` to instruct nats to not persist cache data on disc.

### Backchannel Logout

When the IDP sends a backchannel logout, the `proxy` service stores a logout marker and checks it on every authenticated request. Tokens issued at or before the logout are rejected, even if the service has not seen them before. Tokens issued later stay valid, because the IDP only issues them for sessions it still considers alive, for example for a client with an offline token.

This requires the following:
  -   `PROXY_OIDC_ACCESS_TOKEN_VERIFY_METHOD` must be set to `jwt`.
  -   Access tokens must contain the `sid`, `sub` and `iat` claims. A token without `sid` is not covered by a logout of its session. A token without `iat` is rejected if a logout covers its session or subject.
  -   The IDP must support backchannel logout for the client, and the client must be configured with the `/backchannel_logout` URL of the `proxy` service.
  -   `PROXY_OIDC_SKIP_USER_INFO` must be `false`, which is the default. The IDP is then asked about every token that is not in the cache, so it can still reject a logged out token whose marker is lost, has expired or cannot be read. With `true`, only the markers reject a token.

Logout markers use the store configured via `PROXY_OIDC_USERINFO_CACHE_STORE`, in a separate database named after the cache database with the suffix `-logout-markers`. With the `noop` store, they are kept in memory. With the `memory` store, they are lost on restart and not shared between instances.

Markers are kept for `PROXY_OIDC_MAX_ACCESS_TOKEN_LIFETIME` plus a small buffer, so this value must not be shorter than the access token lifetime configured at the IDP. An access token with a longer lifetime or without an expiration can outlive its marker. Such a token is accepted, and the service logs a warning. With the `nats-js-kv` store, this retention is a setting of the bucket of the markers. It is applied at every start of the service, also to markers that already exist. Before lowering `PROXY_OIDC_MAX_ACCESS_TOKEN_LIFETIME`, wait until the access tokens with the longer lifetime have expired.

If the store of the markers cannot be read, the service does not use the cached claims and asks the userinfo endpoint of the IDP about each request instead. With `PROXY_OIDC_SKIP_USER_INFO=true` there is no such check, so the request is rejected and an outage of the store causes authentication failures.

The IDP decides when a logout is sent. For example, Keycloak does not send one for clients without a backchannel logout URL or for a realm-wide logout of all sessions.


## Presigned Urls

To authenticate presigned URLs the proxy service needs to read signing keys from a store that is populated by the ocs service. Possible stores are:
  -   `nats-js-kv`: Stores data using key-value-store feature of [nats jetstream](https://docs.nats.io/nats-concepts/jetstream/key-value-store)
  -   `opencloudstoreservice`:  Stores data in the legacy OpenCloud store service. Requires setting `PROXY_PRESIGNEDURL_SIGNING_KEYS_STORE_NODES` to `eu.opencloud.api.store`.

The `memory` store cannot be used as it does not share the memory from the ocs service signing key memory store, even in a single process.

Make sure to configure the same store in the ocs service.

Store specific notes:
  -   When using `nats-js-kv` it is recommended to set `OCS_PRESIGNEDURL_SIGNING_KEYS_STORE_NODES` to the same value as `PROXY_PRESIGNEDURL_SIGNING_KEYS_STORE_NODES`. That way the ocs uses the same nats instance as the proxy service.
  -   When using the `nats-js-kv` store, it is possible to set `PROXY_PRESIGNEDURL_SIGNING_KEYS_STORE_DISABLE_PERSISTENCE` to instruct nats to not persist signing key data on disc.
  -   When using `opencloudstoreservice` the `PROXY_PRESIGNEDURL_SIGNING_KEYS_STORE_NODES` must be set to the service name `eu.opencloud.api.store`. It does not support TTL and stores the presigning keys indefinitely. Also, the store service needs to be started.


## Special Settings

When using the OpenCloud IDP service instead of an external IDP:

-   Use the environment variable `OC_URL` to define how OpenCloud can be accessed, mandatory use `https` as protocol for the URL.
-   If no reverse proxy is set up, the `PROXY_TLS` environment variable **must** be set to `true` because the embedded `libreConnect` shipped with the IDP service has a hard check if the connection is on TLS and uses the HTTPS protocol. If this mismatches, an error will be logged and no connection from the client can be established.
-   `PROXY_TLS` **can** be set to `false` if a reverse proxy is used and the https connection is terminated at the reverse proxy. When setting to `false`, the communication between the reverse proxy and OpenCloud is not secured. If set to `true`, you must provide certificates.

## Metrics

The proxy service in OpenCloud has the ability to expose metrics in the prometheus format. The metrics are exposed on the `/metrics` endpoint. There are two ways to run the OpenCloud proxy service which has an impact on the number of metrics exposed.

### 1) Single Process Mode
In the single process mode, all OpenCloud services are running inside a single process. This is the default mode when using the `opencloud server` command to start the services. In this mode, the proxy service exposes metrics about the proxy service itself and about the OpenCloud services it is proxying. This is due to the nature of the prometheus registry which is a singleton. The metrics exposed by the proxy service itself are prefixed with `opencloud_proxy_` and the metrics exposed by other opencloud services are prefixed with `opencloud_<service-name>_`.

### 2) Standalone Mode
In this mode, the proxy service only exposes its own metrics. The metrics of the other OpenCloud services are exposed on their own metrics endpoints.

### Available Metrics
The following metrics are exposed by the proxy service:

| Name | Labels | Description |
| ---- | ------ | ----------- |
| `opencloud_proxy_requests_total` | • `method`: HTTP method of the request | [Counter](https://prometheus.io/docs/tutorials/understanding_metric_types/#counter) metric which reports the total number of HTTP requests |
| `opencloud_proxy_errors_total` | • `method`: HTTP method of the request | [Counter](https://prometheus.io/docs/tutorials/understanding_metric_types/#counter) metric which reports the total number of HTTP requests which have failed. That counts all response codes >= 500. |
| `opencloud_proxy_duration_seconds` | • `method`: HTTP method of the request | [Histogram](https://prometheus.io/docs/tutorials/understanding_metric_types/#histogram) of the time (in seconds) each request took. A histogram metric uses buckets to count the number of events that fall into each bucket |
| `opencloud_proxy_concurrent_service_requests` | • `service`: identifier of the service the request is proxied to | Counts the number of in-flight requests that are being processed at a given time |
| `opencloud_proxy_routing_failure_count` | | Counts the number of inbound requests that cannot be proxied due to a failure of determining how to route it |
| `opencloud_proxy_duration_seconds` | • `service`: identifier of the service the request is proxied to | Classic histogram that measures the duration of proxied HTTP requests, per service |
| `opencloud_proxy_request_total` | • `method`: the HTTP method<br />• `result`: one of `success` (`<=299`), `client-error` (`<= 499`), `server-error` (`>= 500`), depending on the status code in the response of the proxied HTTP request<br />• `services`: identifier of the service the request is proxied to | Counts the number of proxied requests |
| `opencloud_proxy_request_duration_seconds_bucket` | • `method`: the HTTP method<br />• `result`: one of `success`, `client-error`, `server-error`, depending on the status code in the response of the proxied HTTP request<br />• `services`: identifier of the service the request is proxied to | Native histogram that measures the duration of proxied HTTP requests, per service |
| `opencloud_proxy_build_info` | • `version`: build version of the proxy | A gauge with a constant value of `1` |

### Prometheus Configuration
The following is an example prometheus configuration for the single process mode. It assumes that the proxy debug address is configured to bind on all interfaces `PROXY_DEBUG_ADDR=0.0.0.0:9205` and that the proxy is available via the `opencloud` service name (typically in docker-compose). The prometheus service detects the `/metrics` endpoint automatically and scrapes it every 15 seconds.

```yaml
global:
  scrape_interval: 15s
scrape_configs:
  - job_name: opencloud_proxy
    static_configs:
    - targets: ["opencloud:9205"]
```

In order to process native histograms, use this configuration instead:

```yaml
global:
  scrape_interval: 15s
  scrape_native_histograms: true
  scrape_protocols: ['PrometheusProto', 'OpenMetricsText1.0.0']
scrape_configs:
  - job_name: opencloud_proxy
    static_configs:
    - targets: ["opencloud:9205"]
```


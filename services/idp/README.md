# IDP

This service provides a builtin minimal OpenID Connect provider based on [LibreGraph Connect (lico)](https://github.com/libregraph/lico) for OpenCloud.

It is mainly targeted at smaller installations. For larger setups it is recommended to replace IDP with an external OpenID Connect Provider.

By default, it is configured to use the OpenCloud IDM service as its LDAP backend for looking up and authenticating users. Other backends like an external LDAP server can be configured via a set of [enviroment variables](https://docs.opencloud.eu/docs/dev/server/services/idp/environment-variables).

Note that translations provided by the IDP service are not maintained via OpenCloud but part of the embedded  [LibreGraph Connect Identifier](https://github.com/libregraph/lico/tree/master/identifier) package.

## Custom Assets

With `IDP_ASSET_PATH`, the IDP service serves the files of its login pages from a directory on the filesystem, and uses the built-in ones for the files that are missing there. Symlinks in that directory are handled as in the asset directories of the web service: relative symlinks that stay inside the directory work, symlinks that lead out of it and absolute symlinks are treated as missing files. See [Symlinks in the Asset Directories](../web/README.md#symlinks-in-the-asset-directories) for details.

## Configuration

### Custom Clients

By default the `idp` service generates a OIDC client configuration suitable for
using OpenCloud with the standard client applications (Web, Desktop, iOS and
Android). If you need to configure additional client it is possible to inject a
custom configuration via `yaml`. This can be done by adding a section `clients`
to the `idp` section of the main configuration file (`opencloud.yaml`). This section
needs to contain configuration for all clients (including the standard clients).

For example if you want to add a (public) client for use with the oidc-agent you would
need to add this snippet to the `idp` section in `opencloud.yaml`.

```yaml
clients:
- id: web
  name: OpenCloud Web App
  trusted: true
  secret: ""
  redirect_uris:
  - https://opencloud.k8s:9200/
  - https://opencloud.k8s:9200/oidc-callback.html
  - https://opencloud.k8s:9200/oidc-silent-redirect.html
  post_logout_redirect_uris: []
  origins:
  - https://opencloud.k8s:9200
  application_type: ""
- id: OpenCloudDesktop
  name: OpenCloud Desktop Client
  trusted: false
  secret: ""
  redirect_uris:
  - http://127.0.0.1
  - http://localhost
  post_logout_redirect_uris: []
  origins: []
  application_type: native
- id: OpenCloudAndroid
  name: OpenCloud Android App
  trusted: false
  secret: ""
  redirect_uris:
  - oc://android.opencloud.eu
  post_logout_redirect_uris:
  - oc://android.opencloud.eu
  origins: []
  application_type: native
- id: OpenCloudIOS
  name: OpenCloud iOS App
  trusted: false
  secret: ""
  redirect_uris:
  - oc://ios.opencloud.eu
  post_logout_redirect_uris:
  - oc://ios.opencloud.eu
  origins: []
  application_type: native
- id: oidc-agent
  name: OIDC Agent
  trusted: false
  secret: ""
  redirect_uris:
  - http://127.0.0.1
  - http://localhost
  post_logout_redirect_uris: []
  origins: []
  application_type: native
```

### External OpenID Connect Providers

The sign-in page can offer external OpenID Connect providers next to the password login. Each entry of the `authorities` list in the `idp` section of `opencloud.yaml` adds a "Sign in with ..." button:

```yaml
idp:
  authorities:
  - id: pocket-id
    name: Pocket ID
    iss: https://id.example.com
    client_id: opencloud
    client_secret: <secret>
```

`id`, `iss` and `client_id` are required. Register `https://<your OpenCloud>/signin/v1/identifier/oauth2/cb` as the redirect URI at the provider. Its discovery document must list a `userinfo_endpoint` and an `end_session_endpoint`.

Users keep their account, whichever way they sign in. The account has to exist already, the IDP doesn't create it. By default the `preferred_username` claim must match the OpenCloud username. These optional settings change that:

* `scopes`: the requested scopes, `openid` and `profile` by default. `openid` must be one of them.
* `identity_claim_name`: the claim to use instead of `preferred_username`.
* `identity_aliases`: a map from claim values to OpenCloud usernames.
* `identity_alias_required`: only accept users listed in `identity_aliases`.

The provider decides who signs in as which user. If people can choose or change their own username there, they could take over another account, including an admin's. `Admin` and `admin` count as the same user. An email address that the provider doesn't verify has the same problem. If any of this applies, map a claim they can't change:

```yaml
    identity_claim_name: sub
    identity_aliases:
      72b32788-e8be-400c-923b-81923859eb37: alan
    identity_alias_required: true
```

The IDP doesn't ask for a second factor after a sign-in with a provider. If you want one, set it up at the provider.

Signing out of OpenCloud doesn't end the session at the provider.

The answer that signs the user in has larger headers than the one after a password login. Behind nginx it can exceed the default buffer and end in a `502 Bad Gateway`. Setting `proxy_buffer_size 16k;` and `proxy_buffers 8 16k;` prevents that.

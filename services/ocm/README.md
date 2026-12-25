# OCM

The `ocm` service provides federated sharing functionality based on the [sciencemesh](https://sciencemesh.io/) and [ocm](https://github.com/cs3org/OCM-API) HTTP APIs. Internally the `ocm` service consists of the following services and endpoints:

External HTTP APIs:
* sciencemesh: serves the API for the invitation workflow
* ocmd: serves the API for managing federated shares

Internal GRPC APIs:
* ocmproviderauthorizer: manages the list of trusted providers and verifies requests
* ocminvitemanager: manages the list and state of invite tokens
* ocmshareprovider: manages ocm shares on the sharer
* ocmcore: used for creating federated shares on the receiver side
* authprovider: authenticates webdav requests using the ocm share tokens

## Enable OCM

To enable OpenCloudMesh, you have to set the following environment variable.

```console
OC_ENABLE_OCM=true
```

## HTTP Signatures

OCM servers can sign the invites, shares and notifications they send each other. The receiver then knows that a request really comes from the server it names. This is off by default. To turn it on, set:

```console
OCM_HTTP_SIG_ENABLED=true
```

OpenCloud then signs what it sends, except to servers that only know the older signatures, like Nextcloud 31 to 34, verifies the signatures of the invites and shares it receives and publishes its public key at `/.well-known/jwks.json`. `OC_URL` has to be the public HTTPS address of the instance, since the signatures cover it.

*   `OCM_HTTP_SIG_KEY_FILE` is the private key, by default `$OC_BASE_DATA_PATH/ocm/httpsig-ed25519.pem`. It is created on the first start. Keep it on persistent storage.
*   `OCM_HTTP_SIG_MODE=permissive` is the default. Invites and shares without a signature are only accepted from servers that do not announce signing.
*   `OCM_HTTP_SIG_MODE=strict` refuses every invite and share without a valid signature. It also refuses all notifications about changed or removed shares, because these do not name their sender. Changes made on the other server then only take effect there.

Four things to know about Nextcloud 35:

*   It remembers for a day what other servers support. If it knows your server already, shares in both directions can be refused for up to a day after you turned signing on.
*   While signing is on, your users can't accept invites from it. It refuses the signed answer.
*   While signing is on, its users can't accept invites from your server until the Contacts app signs that request, see [nextcloud/contacts#5957](https://github.com/nextcloud/contacts/pull/5957).
*   While signing is on, a new share from your server disappears there after about an hour, because it can't renew the access token. The files stay on your server, but a new share is gone after an hour too.

The discovery document and the public key of another server are only fetched from public addresses, and its certificate has to be valid. `OC_INSECURE` does not change that. OpenCloud connects to them directly, `HTTPS_PROXY` is not used. A trusted server on a private address has to be listed in `ocm.yaml`, even if it does not sign:

```yaml
http_sig_private_peers:
  "peer.example.org":
    - "192.168.10.3:443"
```

The name has no `https://` and no `:443`, other ports belong to it. The address always needs its port.

### Token Exchange

With signing turned on, OpenCloud asks a server that announces the token exchange for an access token, with a signed request, and opens the share with that token instead of its secret. Shares from other servers work as before.

Once a token was asked for, the secret is not used for that share any more, also not after a restart or with signing turned off again. If the other server hands out no token, the share is not available until it does. For this, the storage provider keeps an empty file for each such share in `exchanged` below its storage root. A share that demands the token exchange is refused while signing is off.

## Trust Between Instances

The `ocm` services implements an invitation workflow which needs to be followed before creating federated shares. Invitations are limited to trusted instances, however.

The list of trusted instances is managed by the `ocmproviderauthorizer` service. The only supported backend currently is `json` which stores the list in a json file on disk. Note that the `ocmproviders.json` file, which holds that configuration, is expected to be located in the root of the OpenCloud config directory if not otherwise defined. See the `OCM_OCM_PROVIDER_AUTHORIZER_PROVIDERS_FILE` envvar for more details.

When all instances of a federation should trust each other, an `ocmproviders.json` file like this can be used for all instances:
```json
[
    {
        "name": "OpenCloud Test 1",
        "full_name": "OpenCloud Test provider 1",
        "organization": "OpenCloud One",
        "domain": "cloud1.opencloud.test",
        "homepage": "https://cloud1.opencloud.test",
        "description": "First OpenCloud Example cloud storage",
        "services": [
            {
                "endpoint": {
                    "type": {
                        "name": "OCM",
                        "description": "cloud1.opencloud.test Open Cloud Mesh API"
                    },
                    "name": "cloud1.opencloud.test - OCM API",
                    "path": "https://cloud1.opencloud.test/ocm/",
                    "is_monitored": true
                },
                "api_version": "0.0.1",
                "host": "http://cloud1.opencloud.test"
            },
            {
                "endpoint": {
                    "type": {
                        "name": "Webdav",
                        "description": "cloud1.opencloud.test Webdav API"
                    },
                    "name": "cloud1.opencloud.test Example - Webdav API",
                    "path": "https://cloud1.opencloud.test/dav/",
                    "is_monitored": true
                },
                "api_version": "0.0.1",
                "host": "https://cloud1.opencloud.test/"
            }
        ]
    },
    {
        "name": "OpenCloud Test 2",
        "full_name": "OpenCloud Test provider 2",
        "organization": "OpenCloud Two",
        "domain": "cloud2.opencloud.test",
        "homepage": "https://cloud2.opencloud.test",
        "description": "Second OpenCloud Example cloud storage",
        "services": [
            {
                "endpoint": {
                    "type": {
                        "name": "OCM",
                        "description": "cloud2.opencloud.test Open Cloud Mesh API"
                    },
                    "name": "cloud2.opencloud.test - OCM API",
                    "path": "https://cloud2.opencloud.test/ocm/",
                    "is_monitored": true
                },
                "api_version": "0.0.1",
                "host": "http://cloud2.opencloud.test"
            },
            {
                "endpoint": {
                    "type": {
                        "name": "Webdav",
                        "description": "cloud2.opencloud.test Webdav API"
                    },
                    "name": "cloud2.opencloud.test Example - Webdav API",
                    "path": "https://cloud2.opencloud.test/dav/",
                    "is_monitored": true
                },
                "api_version": "0.0.1",
                "host": "https://cloud2.opencloud.test/"
            }
        ]
    }
]
```

:::info
Note: the `domain` must not contain the protocol as it has to match the [GOCDB site object domain](https://developer.sciencemesh.io/docs/technical-documentation/central-database/#site-object).
:::

The above federation consists of two instances: `cloud1.opencloud.test` and `cloud2.opencloud.test` that can use the Invitation workflow described below to generate, send and accept invitations.

## Invitation Workflow

Before sharing a resource with a remote user this user has to be invited by the sharer.

In order to do so a POST request is sent to the `generate-invite` endpoint of the sciencemesh API. The generated token is passed on to the receiver, who will then use the `accept-invite` endpoint to accept the invitation. As a result remote users will be added to the `ocminvitemanager` on both sides. See [invitation flow](invitation-flow) for the according sequence diagram.

The data backend of the `ocminvitemanager` is configurable. The only supported backend currently is `json` which stores the data in a json file on disk.

## Creating Shares

:::info
The below info is outdated as we allow creating federated shares using the graph API. Clients can now discover the available sharing roles and invite federated users using the graph API.
:::

OCM Shares are currently created using the ocs API, just like regular shares. The difference is the share type, which is 6 (ShareTypeFederatedCloudShare) in this case, and a few additional parameters required for identifying the remote user.

See [Create share flow](create-share-flow) for the according sequence diagram.

The data backends of the `ocmshareprovider` and `ocmcore` services are configurable. The only supported backend currently is `json` which stores the data in a json file on disk.

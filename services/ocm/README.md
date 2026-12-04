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

## HTTP signatures

Set `OCM_HTTP_SIG_ENABLED=true` to sign outbound OCM invite acceptances, shares, and notifications and verify signatures on incoming OCM requests. Signing is disabled by default. Keep `OC_ENABLE_OCM=true` and configure `OC_URL` with the public HTTPS address peers use to reach this instance. When enabled, OCM discovery publishes the `http-sig` capability and a public JWKS URL.

`OCM_HTTP_SIG_MODE` defaults to `permissive`. This mode accepts unsigned invite acceptances and shares from eligible peers that do not advertise `http-sig`. For compatibility with older peers, it also accepts legacy notifications and ignores their signature headers because the legacy format has no sender identity. Standard notifications require valid signatures. Set the mode to `strict` to require valid signatures on incoming OCM requests and refuse legacy notifications. Strict mode requires `OCM_HTTP_SIG_ENABLED=true` and publishes the `must-use-http-sig` discovery criterion.

`OCM_HTTP_SIG_KEY_FILE` points to a persistent PKCS#8 Ed25519 PEM private key and defaults to `$OC_BASE_DATA_PATH/ocm/httpsig-ed25519.pem`. The service creates this key at startup when signing is enabled and the file is absent. Disabling signing leaves the file on disk for reuse. Keep each peer's private key on persistent storage so it retains the same key ID across restarts.

For explicitly trusted peers whose HTTPS endpoints resolve to private sockets, configure the allowed addresses in the top-level `http_sig_private_peers` map in `ocm.yaml`. The map is YAML-only and applies to peer discovery, JWKS retrieval, and notification delivery. Use the same authority, including its port when present, as in the peer's HTTPS URL.

```yaml
http_sig_enabled: true
http_sig_mode: strict
http_sig_private_peers:
  "peer.example:9443":
    - "192.168.10.3:9443"
    - "[fd00::10]:9443"
```

TLS certificate verification for signature metadata uses the system trust store. The existing per-client TLS settings for the invitation manager, share provider, storage provider, and ScienceMesh remain independent.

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

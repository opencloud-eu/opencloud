# Storage PublicLink

The `storage-publiclink` service provides storage backend functionality for public link shares in OpenCloud. It implements the CS3 storage provider interface specifically for working with public link shared resources.

## Overview

This service is part of the storage services family and is responsible for:
- Providing access to publicly shared resources
- Handling anonymous access to shared content

## Integration

The storage-publiclink service integrates with:
- `sharing` service - Manages and persists public link shares
- `frontend` service - Provides HTTP/WebDAV access to public links
- Storage drivers - Accesses the actual file content

## Storage Registry

The service is registered in the gateway's storage registry with:
- Provider ID: `7993447f-687f-490d-875c-ac95e89a62a4`
- Mount point: `/public`
- Space types: `grant` and `mountpoint`

See the `gateway` README for more details on storage registry configuration.

## Access Control

Public link shares can be configured with:
- Password protection
- Expiration dates
- Read-only or read-write permissions
- Download limits

## Brute Force Protection

Password protected public links are protected against guessing the password: the service counts the wrong passwords that are sent for a link. By default, 5 wrong passwords are allowed within one hour:

- `STORAGE_PUBLICLINK_BRUTE_FORCE_MAX_ATTEMPTS=5`
- `STORAGE_PUBLICLINK_BRUTE_FORCE_TIME_GAP=1h`

Once there were more, the link is blocked, and requests for it are answered with the HTTP status `429 Too Many Requests`. The link is blocked for everyone, also for requests with the correct password. It becomes accessible again as soon as no more than the allowed number of failed attempts happened within the time gap. Depending on when the attempts happened, that takes between a moment and the whole time gap.

To disable the protection, set one of the two values to `0`.

The failed attempts are kept in a store, which is configured with the `STORAGE_PUBLICLINK_STORE_*` settings. By default, this is the `nats-js-kv` store that the other services use as well. When the service is scaled, all instances must use the same store, so that they count together.

The entries in the store expire on their own: the entry of a link is removed one time gap after the last failed attempt for it was stored.

Public links without a password don't use the store, and stay accessible when it can't be reached. As long as the store can't be read, public links with a password are not accessible, and requests that send a password are answered with `429 Too Many Requests`, also for a link without a password: the check of a password is registered in the store before the link is looked up, and only the lookup tells whether the link has a password.

A failed attempt that can't be written to the store is counted in the memory of the instance that received it, until it can be stored together with a later attempt, or until it is older than the time gap. So while the store can be read but not written, each instance enforces the limit on its own, and an instance that is restarted forgets the attempts it had in memory. While this is the case, every wrong password is answered with `429 Too Many Requests` instead of `401 Unauthorized`, and an error is logged for it. The correct password is still accepted, until the link is blocked.

The `noop` store keeps nothing, so with it the service is always in this state: the failed attempts are only counted in the memory of each instance, they are lost when the instance restarts, and every wrong password is answered with `429 Too Many Requests`. It is not meant for production use of this service.

Within one instance, the limit is exact, also for wrong passwords that are sent at the same time. With several instances it is not: failed attempts that different instances register at the same moment can overwrite each other in the store. Every instance still enforces the limit for the passwords that it checks itself, so in the worst case, the number of wrong passwords that can be tried is the limit times the number of instances.

To enforce the limit for requests that arrive at the same time, an instance only checks a few passwords of the same link in parallel: one more than the number of failed attempts that are left, i.e. 6 with the default limit and no failed attempts. Further requests with a password for that link wait until one of the checks has finished.

The protection logs a warning when a link gets blocked, and an error when the store fails. The warning is only logged when the failed attempt that blocks the link could be stored: while the attempts can't be stored, only the errors are logged, one for every wrong password. These log entries never contain the token of the link. They name the link with `share_key`, the SHA-256 hash of its token, which is also the key under which its failed attempts are stored: `printf '%s' '<token>' | sha256sum` gives the `share_key` of a link. The `nats-js-kv` store encodes its keys with base32, together with the name of the table, so in the bucket the entry is not listed under the plain `share_key`.

## Scalability

The storage-publiclink service can be scaled horizontally.

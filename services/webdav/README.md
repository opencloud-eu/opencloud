# Webdav

The webdav service, like the [frontend](../frontend) service, provides a HTTP API following the webdav protocol. It receives HTTP calls from requestors like clients and issues gRPC calls to other services executing these requests. After the called service has finished the request, the webdav service will render their responses in `xml` and sends them back to the requestor.

## Endpoints Overview

Currently, the webdav service handles request for two functionalities, which are `Thumbnails` and `Search`.

### Thumbnails

The webdav service provides various `GET` endpoints to get the thumbnails of a file in authenticated and unauthenticated contexts. It also provides thumbnails for spaces on different endpoints.

#### Who Makes a Thumbnail

Four parties can turn a file into a thumbnail:

- the **generator** (imagor, or the thumbnails service in its place) scales images
- the **built-in text converter** in the webdav service renders plain text
- an **Apache Tika server**, when configured, extracts a preview image from documents, ebooks, office files, audio, camera raws and more
- a **video generator** (imagorvideo), when configured, extracts a frame or an animation from videos, see [Videos](#videos)

A thumbnail is only attempted for a type that is announced (`OC_THUMBNAILS_ADDITIONAL_SOURCE_TYPES` plus the built-in list), that Tika takes (named in the Tika list, or any type when the list contains `*`) or that the video generator takes. Every other type answers `404` without the file being read. For the types that pass, the first rule that applies wins:

1. a type the Tika list names goes to Tika, even an image (that is how camera raws get a preview: reva types them as images, and no generator reads them)
2. a type the video generator takes goes there
3. plain text goes to the built-in text converter
4. an image goes to the generator as it is
5. anything else goes to Tika if the Tika list contains `*`
6. what is left is an announced type, and it goes to the generator as it is, which answers whether it can read it

So `*` never sends an image to Tika. An image type that only Tika can read has to be named in the Tika list.

#### Typical Setups

| File                  | No Tika          | Tika, default list | Default list plus `*` | List is only `*`         | Empty list       |
| --------------------- | ---------------- | ------------------ | --------------------- | ------------------------ | ---------------- |
| `photo.jpg`           | generator        | generator          | generator             | generator                | generator        |
| `photo.nef` (raw)     | no preview       | Tika               | Tika                  | generator, 404           | no preview       |
| `report.pdf`, `.docx` | no preview       | Tika               | Tika                  | Tika                     | no preview       |
| `song.mp3`            | no preview       | Tika               | Tika                  | Tika                     | no preview       |
| `board.ggs`           | no preview       | Tika               | Tika                  | Tika                     | no preview       |
| `notes.txt`           | built-in         | built-in           | built-in              | built-in                 | built-in         |
| `archive.zip`         | no preview       | no preview         | Tika                  | Tika                     | no preview       |

- **Default list plus `*`**: `OC_TIKA_ADDITIONAL_THUMBNAIL_MIME_TYPES=*`
- **List is only `*`**: `OC_TIKA_THUMBNAIL_MIME_TYPES=*`. This replaces the default list, so the raws are no longer named and fall to the generator.
- **Empty list**: `OC_TIKA_THUMBNAIL_MIME_TYPES=""`. This keeps a Tika server that is shared with the search service for search alone.
- "no preview" means no attempt is made, and the request answers `404`.

#### Tika and Thumbnails

Set `OC_TIKA_URL` (or `WEBDAV_TIKA_URL`) to an Apache Tika server 4.2.0 or newer, started with `TIKA_PRESETS=thumbnail`. The webdav service calls `PUT /unpack/preset/thumbnail`, which only exists with that preset active.

The preset is configurable with `OC_TIKA_THUMBNAIL_PRESET` (or `WEBDAV_TIKA_THUMBNAIL_PRESET`), `thumbnail` by default. The service then calls `PUT /unpack/preset/<name>`, so a preset of your own has to be active on the Tika server. It has to bring the same filter as the built-in one and unpack only the raster images Tika marks as `THUMBNAIL` or `RENDERING`, because the service takes the first image in the answer as the thumbnail. The preset must not be empty. After changing the preset, empty the thumbnail cache (see Expiry below).

The Tika list starts from a default list: the formats a Tika release serves a thumbnail for, which are documents, ebooks, office and iWork files, GeoGebra, audio cover art and camera raws. It is configured with these variables:

- `OC_TIKA_ADDITIONAL_THUMBNAIL_MIME_TYPES` adds to the default list. This is the usual way to send more to Tika, including `*` for every type that no other rule claims.
- `OC_TIKA_THUMBNAIL_MIME_TYPES` replaces the default list. Use it to remove types from the default list, or set it empty to send nothing. Whatever it holds is the whole list, so a value of `*` alone drops the camera raws (see the table above).

An entry can map a type to the name Tika uses for it, for example `image/x-nikon-nef:image/x-raw-nikon`. That name decides which Tika parser reads the file. A raw photo that Tika only detects as a plain tiff is parsed as a tiff, and its embedded preview is never found. Every format in the default list is detected correctly without a mapping. The mapping is meant for the next format whose detection stops one level short.

##### Tika Before 4.2.0

`TIKA_PRESETS` is read by Tika 4.2.0 and newer. A 4.1.x server serves the same route when its config file activates the preset:

```json
{
  "server": { "port": 9998, "host": "0.0.0.0" },
  "presets": { "thumbnail": true }
}
```

It is passed with `-c /tika-config.json`. The `server` block has to be in the file, because the file replaces what the command line would set.

#### Announced Types and Output Types

Announcing a type and sending it to Tika are separate settings:

- `OC_THUMBNAILS_ADDITIONAL_SOURCE_TYPES` decides what `oc:has-preview` reports in a listing.
- The Tika list decides who makes the image.

A type that Tika takes is attempted even when it is not announced. A direct request can therefore get a preview that a listing reports as absent. Audio and GeoGebra are not announced by default, because only Tika extracts their previews. With Tika, add them to `OC_THUMBNAILS_ADDITIONAL_SOURCE_TYPES` (for example `audio/mpeg,audio/flac,audio/ogg,application/vnd.geogebra.slides,application/vnd.geogebra.pinboard`) so listings report their previews again.

The thumbnail is written in the type that the **file's** own type maps to (`OC_THUMBNAILS_ADDITIONAL_OUTPUT_TYPES`), not in whatever Tika returns. The answer is the same before and after a cache hit. A Windows binary maps to `image/png` by default, because the icon Tika reads from it has transparency that a JPEG would flatten onto black.

#### Thumbnail Cache

The webdav service caches the thumbnails it generates. Choose a backend with `WEBDAV_THUMBNAILS_CACHE_BACKEND`:

| Backend          | Use case                                                                   |
| ---------------- | -------------------------------------------------------------------------- |
| `file` (default) | single instance, entries under `$OC_BASE_DATA_PATH/thumbnails/cache`, change with `WEBDAV_THUMBNAILS_CACHE_DIR` |
| `s3`             | several instances behind a load balancer that share one cache              |
| `memory`         | bounded, drops its oldest entries first                                    |
| `none`           | turns caching off on purpose                                               |

`s3` needs a bucket, a region and credentials. A service other than AWS also needs `WEBDAV_THUMBNAILS_CACHE_S3_ENDPOINT`, and it is always addressed over https. While previews are enabled, an unknown backend or an incomplete `s3` configuration fails at startup rather than running without a cache.

##### What Is Cached

- every generated thumbnail, one entry per size
- once per file, the image Tika or the text converter made of it, so a second size does not extract again
- the fact that a file holds no image at all, so the extractor is asked only once

A failed extraction (Tika unreachable, preset not active, a broken file) is not cached and is retried on the next request.

##### Expiry

Entries never expire. A changed file gets new entries, because the key contains the file's checksum. An extractor that learns a new format, however, does not revisit files it has already answered for. After such an upgrade (a new Apache Tika release, for example), or after changing `OC_TIKA_THUMBNAIL_PRESET`, empty the cache (`WEBDAV_THUMBNAILS_CACHE_DIR`, or the bucket) so those files are asked again.

#### Thumbnail Query String Parameters

Clients can request thumbnail previews for files by adding `?preview=1` to the file URL. Requests for files with no thumbnail available respond with HTTP status `404`.

The following query parameters are supported:

| Parameter | Required | Default Value                                              | Description                                                                     |
| --------- | -------- | ---------------------------------------------------------- | ------------------------------------------------------------------------------- |
| preview   | YES      | 1                                                          | generates preview                                                               |
| x         | NO       | 32, when y is absent too                                   | horizontal target size, absent leaves the width unconstrained, `0` is an error  |
| y         | NO       | 32, when x is absent too                                   | vertical target size, absent leaves the height unconstrained, `0` is an error   |
| scalingup | NO       | 0                                                          | accepted for compatibility but ignored; not forwarded to the generator          |
| a         | NO       | none                                                       | accepted for compatibility but ignored; this service has never honored it, so the chain below decides |
| c         | NO       | none                                                       | accepted for compatibility but ignored; the cache key holds the file's checksum, so a changed file gets a new thumbnail without it |
| processor | NO       | none, the chain below decides                              | preferred thumbnail processor                                                   |

#### Thumbnail Resolution

`WEBDAV_THUMBNAILS_RESOLUTIONS` is a ladder of edge lengths, not a list of boxes. Its largest entry is also the largest thumbnail this service asks a generator for, which is why it tops out at 2048: `fill` and `stretch` enlarge a small source to fill the box, so a higher rung lets a tiny image cost whatever that box costs. Each axis of a request is rounded up to the next length on the ladder, on its own, so a thumbnail never comes back in a different orientation than it was asked for. The largest length is the cap: a request above it, and an axis left unconstrained, get that one.

Example with the default ladder (16, 32, 64, 128, 192, 256, 320, 384, 448, 512, 640, 768, 1024, 1280, 1920, 2048):

Requested: 18x12\
Returned: 32x16

Entries written as `WidthxHeight` are still accepted and contribute both of their sides to the ladder, each capped at 2048, the largest box the built-in generator accepts by default. A configuration written for the old box list, which reached 7680x4320, keeps working that way. A larger length has to be a plain one, with the generator's `THUMBNAILS_MAX_OUTPUT_WIDTH` and `THUMBNAILS_MAX_OUTPUT_HEIGHT` raised to match.

Rounding onto the ladder is also what the cache is keyed on, so requests that produce the same image share one entry.

The response is therefore not exactly the requested box: rounding up makes it larger, and an aspect-preserving operation makes it smaller on one axis. A client has to scale what it gets instead of trusting its own numbers.

#### Thumbnail Processors

Normally, an image might get cropped when creating a preview, depending on the aspect ratio of the original image. This can have negative impacts on previews as only a part of the image will be shown. When using an _optional_ processor in the request, cropping can be avoided by defining on how the preview image generation will be done. The following processors are available:

- `resize` resizes the image to the specified width and height and returns the transformed image (distorts to the exact box).
- `fit-in` scales the image down to fit within the specified maximum width and height, preserving aspect ratio and never upscaling. The result is smaller than the box on one axis, it is not padded to it.
- `fill`: creates an image with the specified dimensions and fills it with the scaled source image. To achieve the correct aspect ratio without stretching, the source image will be cropped.

The following are **legacy aliases** kept for compatibility:

- `thumbnail` is a legacy alias for `fill` (center-crop to the exact box, may upscale).
- `fit` is a legacy alias for `fit-in`.

Naming one of them decides the behavior on its own, legacy alias or imagor name. A name nobody knows is treated like no processor at all.

To apply one of those, a query parameter has to be added to the request, like `?processor=fit-in`.

Without a processor two things decide, in this order. An unconstrained axis is always fitted, because there is no box to crop to, so `?y=512` needs nothing else. Otherwise the source type decides, `resize` for gifs and `fill` for everything else.

#### Thumbnail Generator

The thumbnails themselves are made by a generator the webdav service POSTs to, configured with `WEBDAV_THUMBNAILS_GENERATOR_URL` (and `WEBDAV_THUMBNAILS_GENERATOR_TIMEOUT`). The built-in thumbnails service speaks the imagor image endpoint, so a real [imagor](https://imagor.net) can be put in its place without changing anything else. A source the generator cannot read answers `404`, one that is too large `403`, and `WEBDAV_THUMBNAILS_MAX_INPUT_IMAGE_FILE_SIZE` caps what is sent at all; `OC_THUMBNAILS_MAX_INPUT_IMAGE_FILE_SIZE` sets this and the generator's own cap together, so one does not send what the other refuses. A generator that refuses because it is busy answers `429` with its own `Retry-After`, so a client can come back instead of treating it as a missing preview. A cropping resize asks the generator for a smart crop, so what survives is the region that carries the image; the built-in thumbnails service answers the same request with a centre crop.

Three settings say what is made of what. Each one is merged onto the built-in defaults, which is what their `ADDITIONAL` says: naming one type does not take the answer away from the others, and an entry for a type the defaults already answer for replaces that one entry. The first takes bare mime types, the other two take `key:value` entries:

| Environment variable                 | Description                                                                                                                                                  |
| ------------------------------------ | ------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| `OC_THUMBNAILS_ADDITIONAL_SOURCE_TYPES`      | Types a preview is announced and attempted for, e.g. `image/vnd.microsoft.icon` for a generator that reads icons. The webdav, graph and ocdav side all read this one name |
| `OC_THUMBNAILS_ADDITIONAL_OUTPUT_TYPES`      | The type a thumbnail is returned in, per source type, as `mime:mime` entries, e.g. `image/vnd.microsoft.icon:image/png`                                      |
| `OC_THUMBNAILS_ADDITIONAL_GENERATOR_FORMATS` | The formats the generator writes, as `mime:format` entries, e.g. `image/webp:webp`. The format is the name its own `format(...)` filter uses                 |

Reading them as a chain: a source type is mapped to the type its thumbnail is returned in, and that type is asked for by the name the generator knows it under. An icon becomes `image/png`, which the generator is asked for as `format(png)`. A type nobody mapped becomes a JPEG, and so does a mapping onto a type this service has no format name for: what a generator behind the URL really writes is its own business, and a wrong guess here must not keep the service from starting.

The defaults return `image/png` for png, icon and windows binary sources, keep `image/gif` for a gif and return `image/jpeg` for everything else, so a client must read the response's `Content-Type` instead of assuming the type it got before.

Previews can be switched off entirely with `OC_DISABLE_PREVIEWS`. Search keeps working, every thumbnail path answers `404`, and nothing here is read or checked: a typo in the resolutions, the cache backend or the type mapping surfaces when previews are switched back on, not before.

In the single binary nothing has to be set: the generator URL defaults to the built-in thumbnails service. A deployment that runs the services in separate containers has to point `WEBDAV_THUMBNAILS_GENERATOR_URL` at its thumbnails service or at an imagor, because `127.0.0.1` does not reach it from there. [MIGRATION.md](MIGRATION.md) says what else an existing deployment has to change.

#### Videos

Previews of videos are made by a second generator, an [imagorvideo](https://github.com/cshum/imagorvideo) or anything that answers the same URLs. Set `WEBDAV_THUMBNAILS_VIDEO_GENERATOR_URL` to switch them on. It is empty by default, and videos then get no preview. imagorvideo is an imagor with ffmpeg added, so one instance can serve both URLs. A separate instance keeps ffmpeg away from the images and lets the built-in thumbnails service stay the generator for them.

A video is handled in two steps:

1. The video is posted to the video generator once, which extracts an image from it: one frame, or an animation. The image is fitted into a box of `WEBDAV_THUMBNAILS_VIDEO_RESOLUTION` pixels (`512` by default) and kept in the thumbnail cache.
2. Every requested size is scaled down from that image by the generator for images, like any other thumbnail. It is never enlarged, so a request for a larger box gets the image in the size it was extracted in.

| Environment variable                          | Description                                                                                                                                      |
| --------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------ |
| `WEBDAV_THUMBNAILS_VIDEO_GENERATOR_URL`       | Base URL of the video generator, e.g. `http://imagorvideo:8000`. Empty switches previews of videos off                                           |
| `WEBDAV_THUMBNAILS_VIDEO_FILTERS`             | The types sent there and the filters each is extracted with, as `type:filters` entries. `video/*` by default: every video, one frame            |
| `WEBDAV_THUMBNAILS_VIDEO_RESOLUTION`          | Edge length of the box the image is extracted in, which is also the largest preview a video gets                                                 |
| `WEBDAV_THUMBNAILS_VIDEO_MAX_INPUT_FILE_SIZE` | Largest video a preview is made of, `200MB` by default. A larger one answers `403` without being read                                            |
| `WEBDAV_THUMBNAILS_VIDEO_GENERATOR_TIMEOUT`   | Timeout for the upload and the extraction together, `120s` by default                                                                            |

The filters are a chain of calls in imagorvideo's own syntax, joined with a colon, and reach it unchanged:

- `video/*` sends every video without a filter, and imagorvideo picks a frame itself
- `video/*:seek(0.1)` takes the frame around a tenth into the video
- `video/*:gif(12,4)` makes an animation of 12 frames spread over the video, played at 4 frames per second
- `video/mp4:seek(1m):gif(2s,10),video/*` makes a two second clip of an mp4 and a frame of every other video

A type can be a whole family like `video/*`, which an entry for the exact type wins over. Whatever the setting holds is the whole list, so a list without `video/*` only sends the types it names.

An animation needs a second setting, because the type a thumbnail is returned in comes from the type of the file, as for every other source: `OC_THUMBNAILS_ADDITIONAL_OUTPUT_TYPES=video/*:image/gif`. Without it the thumbnail is a JPEG and shows the first frame only. For an animated WebP, map the videos to `image/webp` and add `image/webp:webp` to `OC_THUMBNAILS_ADDITIONAL_GENERATOR_FORMATS`, which needs an imagor as the generator for images.

The image is extracted in the type the thumbnail is returned in. A `format(...)` in the filters names another one for the extraction alone, e.g. `video/*:gif(12,4):format(webp)` to keep the cached image small while the thumbnail stays a GIF. The generator for images has to read that type.

Things to know:

- **Announcing.** `oc:has-preview` and the graph API only announce the types named in `OC_THUMBNAILS_ADDITIONAL_SOURCE_TYPES`, which takes no families. Name the video types there as well, e.g. `video/mp4,video/quicktime,video/webm,video/x-matroska`, or a client that asks first never requests the preview.
- **Uploads.** The whole video is uploaded to the video generator. imagor refuses an upload that is no image and one over its own size limit by default, so set `UPLOAD_LOADER_ACCEPT` and `UPLOAD_LOADER_MAX_ALLOWED_SIZE` on it to match.
- **Animations are large.** Their size grows with the box and with every frame. An extracted image over 8 MB is not kept in the cache and is extracted again for every size, so keep `WEBDAV_THUMBNAILS_VIDEO_RESOLUTION` and the number of frames small.
- **Changing the filters or the box** extracts every video again on its next request. Thumbnails that were already made stay in the cache until it is emptied (see Expiry above).
- **Tika wins.** A video type the Tika list names goes to Tika, not to the video generator.

### Search

The webdav service provides access to the search functionality. It offers multiple `REPORT` endpoints for getting search results.

See the [search](https://github.com/opencloud-eu/opencloud/tree/main/services/search) service for more details about search functionality.

## Scalability

The webdav service persists generated thumbnails to its thumbnail cache (file backend by default). When running multiple instances behind a load balancer, point `WEBDAV_THUMBNAILS_CACHE_BACKEND` at a shared `s3` bucket so all instances read and write the same cache; otherwise each instance keeps its own on-disk cache.

---
title: "7. Extending the Keyword Query Language"
---

* Status: proposed
* Deciders: @aduffeck, @butonic, @dschmidt
* Date: 2026-12-03

Reference: https://github.com/opencloud-eu/opencloud/pull/2632 (dotted field names, merged) and https://github.com/opencloud-eu/opencloud/pull/3212 (geo predicates)

## Context and Problem Statement

OpenCloud search takes its queries in Microsoft's Keyword Query Language (KeyQL, formerly KQL). [ADR 0020 of oCIS](https://github.com/owncloud/ocis/blob/f7a5f09e79d1b7aa986491489492f2cfaa82743c/ocis/adr/0020-file-search-query-language.md) chose it because it is documented, familiar to users of Microsoft 365 and independent of the search engine behind it. Our parser implements a subset of the [syntax reference](https://learn.microsoft.com/en-us/sharepoint/dev/general-development/keyword-query-language-kql-syntax-reference).

The language has no answer for some things our index can do, and we have already extended it once:

* **Dotted field names.** Microsoft's field names are a flat list of managed properties that an administrator maps. Our index holds the facets of a driveItem, and since https://github.com/opencloud-eu/opencloud/pull/2632 a query names them the way the Graph API returns them: `audio.artist:Beatles`, `photo.cameraMake:Canon`. That went in without a recorded decision.
* **Geo predicates.** Files carry a geo position, both engines can filter on it, and the language has no geo operations at all. SharePoint only knows distance as a [sort formula](https://learn.microsoft.com/en-us/sharepoint/dev/general-development/sorting-search-results-in-sharepoint#examples) in the sort specification of a request, outside the query language, and it orders results without filtering them. https://github.com/opencloud-eu/opencloud/pull/3212 adds them.

More cases will follow. So far nothing says whether we may add to the language, what an addition has to look like, and what we call the result. This ADR settles that for all extensions and records the one that exists. Geo predicates serve as the example.

### What the language is called

Microsoft documented the language as "Keyword Query Language (KQL)" for years, the syntax reference carried that name at least since it moved from MSDN in 2017. On 2025-09-30 the syntax reference was renamed to "Keyword Query Language (KeyQL)" ([SharePoint/sp-dev-docs#10416](https://github.com/SharePoint/sp-dev-docs/pull/10416), followed by #10419 for the table of contents). The page keeps its URL, which still ends in `kql-syntax-reference`. The Microsoft Graph documentation of the search API still says KQL (checked 2026-12-03). KQL is also the short form of the unrelated Kusto Query Language, which is the likely reason for the rename.

## Decision Drivers

* A query that is valid in Microsoft's language has to keep its meaning, otherwise the reason for choosing the language is gone.
* Filters have to combine with the rest of a query through `AND`, `OR`, `NOT` and groups. A filter that lives outside the query string cannot do that.
* Both engines, bleve and OpenSearch, have to give the same answer.
* It has to be obvious to a reader of a query, and of our documentation, which parts are ours.
* An extension must not get in the way of a field or a syntax Microsoft or we add later.

## Considered Options

### Option 1: Do not extend the language

Capabilities the language lacks become separate request parameters next to the query string, for geo for example a `filter` object in the search request.

* Good: the query language stays exactly Microsoft's.
* Bad: such a filter cannot be negated, cannot be one side of an `OR`, and is unavailable wherever only a query string is passed on, for example in a saved search or a query template.
* Bad: every capability needs its own API surface.

### Option 2: Adopt FQL for what KeyQL lacks

Microsoft has a second, more technical language, the [FAST Query Language](https://learn.microsoft.com/en-us/sharepoint/dev/general-development/fast-query-language-fql-syntax-reference), with operators written as functions.

* Good: an existing specification.
* Bad: a second language with its own parser, for users and for us.
* Bad: it has no geo operations either, so the first extension would still be our own.

### Option 3: Extend the language with new keywords or fields

For example `near:"48.2,16.3,5km"` or `within:...`.

* Good: looks like the rest of the language.
* Bad: every extension takes a name out of the space of field names, and nothing tells a reader that it is not a field.
* Bad: the arguments have to be packed into a string value with a syntax of their own.

### Option 4: Namespaced function predicates on a field (chosen)

An extension is a function with a namespace, written where a value would stand: `location:geo.distance(48.2, 16.3, 5km)`.

* Good: the field stays the field, the predicate replaces only the value. Everything the language does with a restriction keeps working: `AND`, `OR`, `NOT`, groups, and the keyed group `location:(geo.distance(...) OR geo.bbox(...))`.
* Good: the namespace marks the predicate as an extension and keeps extensions from colliding with each other. It cannot collide with a dotted field name either: a field stands in front of the operator, a predicate behind it.
* Good: the form does not exist in Microsoft's language, so no valid query changes its meaning.
* Bad: the words `geo.distance(`, `geo.bbox(` and `geo.polygon(` cannot be searched as free text without quotes.

## Decision Outcome

Chosen option: 4, namespaced function predicates.

We extend the language where Microsoft's has nothing comparable, under these rules:

1. **Field names follow the driveItem.** A property the Graph API returns on a driveItem is queried under the same name, with a dot for each level: `audio.artist`, `photo.cameraMake`. This is the extension from https://github.com/opencloud-eu/opencloud/pull/2632, recorded here.
2. **Nothing existing changes its meaning.** A query that is valid in Microsoft's language means the same with us. An extension uses a form that is not valid there.
3. **A new capability is a predicate `namespace.name(arguments)` in the place of a value.** It applies to the field in front of it, or to the field of the keyed group it stands in, like any other value. Without a field it is an error.
4. **A predicate applies to fields of one kind.** Used on another field it is an error, not an empty result.
5. **Both engines answer the same.** An extension comes with cases in the search parity suite. Input that one engine cannot answer is rejected before it reaches either.
6. **Invalid input is a 400 with a message that names the problem.** This is stricter than Microsoft, which answers most malformed queries with an empty result.
7. **Every extension is documented** in the extensions section of the search README, with a note that it is not part of Microsoft's language.
8. **A new namespace or predicate needs a pull request that names this ADR.** A new kind of extension, anything that is not a predicate in the place of a value, needs a new ADR.

### The name

We call the language KeyQL, as Microsoft does now. It is the same language under its newer name, and the name no longer clashes with the Kusto Query Language.

Code and documentation still say KQL: the `pkg/kql` package, comments, the description of `SEARCH_QUERY_TEMPLATE`, the search README. They are to be renamed. New text uses KeyQL from now on, existing names are changed in their own pull requests. No configuration key or API field carries the name, so the rename does not change an interface.

What we implement is "KeyQL with OpenCloud extensions". It is not FQL: we take the function form for predicates, nothing else of that language.

### Example: geo predicates

The `geo` namespace applies to geopoint fields, currently `location`:

* `location:geo.distance(lat, lon, radius)` within a radius of a point, with the units `km`, `m` and `mi`
* `location:geo.bbox(minLat, minLon, maxLat, maxLon)` inside a bounding box
* `location:geo.polygon(lat lon, lat lon, ...)` inside a polygon

They follow the rules above: `mediatype:image AND NOT location:geo.distance(48.2, 16.3, 5km)` combines like any restriction, `name:geo.distance(...)` and a latitude of 95 are a 400, and the parity suite holds both engines to the same hits.

### Out of scope

* Sorting, for example by distance. The language only filters, sorting is a parameter of the search request.
* Where our parser deviates from Microsoft's language without intending to. Those are bugs and get fixed towards Microsoft's behaviour.

### Implementation Steps

1. Merge the geo predicates (https://github.com/opencloud-eu/opencloud/pull/3212) with the extensions section in the search README.
2. Link this ADR from that section.
3. Document the dotted field names in the same section.
4. Rename KQL to KeyQL in documentation, comments and descriptions, then in package names.

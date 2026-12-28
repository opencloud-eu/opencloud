---
title: "11. Custom Metadata on Files"
---

* Status: proposed
* Deciders: @dschmidt
* Date: 2026-12-28

Reference: [#4493](https://github.com/opencloud-eu/opencloud/pull/4493), [#4312](https://github.com/opencloud-eu/opencloud/pull/4312), [#4316](https://github.com/opencloud-eu/opencloud/pull/4316), [libre-graph-api#35](https://github.com/opencloud-eu/libre-graph-api/pull/35), [libre-graph-api#93](https://github.com/opencloud-eu/libre-graph-api/pull/93)

## Context and Problem Statement

Apps and users want to attach their own metadata to a file: a status, a priority, a due date, a project number, a place. There are three ways to offer this, each with a draft pull request, and so far they were treated as competing. This record proposes how they fit together.

### What exists today

**Custom WebDAV properties.** Next to the properties the server computes, such as the size or the ETag, a client can set any property of its own on a file with `PROPPATCH` and read it with `PROPFIND`. The server only stores it and gives it no meaning. (RFC 4918 calls the first kind live and the second kind dead properties.) The storage keeps it as arbitrary metadata (the `ArbitraryMetadata` of a CS3 resource), which the storage drivers (decomposedfs, posix) write as one extended attribute per property: `user.oc.md.<namespace>/<name>`. The value is text, nothing says whether `5` is a number. These properties are not indexed, and the Graph API does not return them.

**Facets** (`audio`, `image`, `location`, `photo` of a driveItem). The search service extracts them from the file and writes them as arbitrary metadata too, one key per field (`libre.graph.audio.artist`). Their fields and types are fixed in the code, as the types of the Libre Graph SDK that every service compiles in. They are indexed and searchable. This record does not change them.

### The three ways to add custom metadata

**Typed custom WebDAV properties.** RFC 4316 lets a client name the type of the value of a custom property with `xsi:type`. Prototyped in [#4493](https://github.com/opencloud-eu/opencloud/pull/4493).

```xml
<x:priority xmlns:x="http://example.org/ns" xsi:type="xs:long">5</x:priority>
```

**Open extensions**, a term of the Microsoft Graph API: an app attaches a named group of properties to a resource without defining them anywhere first. Prototyped in [#4312](https://github.com/opencloud-eu/opencloud/pull/4312).

```http
POST /graph/v1beta1/drives/{drive-id}/items/{item-id}/extensions

{"extensionName": "com.example.project", "priority": 5, "due": "2026-10-01"}
```

**Schema extensions**, also a term of the Microsoft Graph API: a group of properties with fixed names and types is defined once, for all files. In Microsoft Graph an app registers the definition through the API. Here an administrator would put it into a configuration file. Prototyped in [#4316](https://github.com/opencloud-eu/opencloud/pull/4316).

```yaml
schemaExtensions:
  - id: contoso_project
    targetTypes: [driveItem]
    properties:
      - {name: priority, type: Integer}
      - {name: due, type: DateTime}
```

```http
PATCH /graph/v1beta1/drives/{drive-id}/items/{item-id}

{"contoso_project": {"priority": 5}}
```

Microsoft Graph has open extensions on a driveItem only in its beta version, which it does not support for production use: an extension can be created and read, with at most 100 extensions per item, five per app and 50 KB per extension. Its v1.0 has none. Schema extensions exist in both versions, but only for directory, mail and calendar resources (users, groups, devices, contacts, events, messages, posts and a few more), not for a driveItem. The properties of an open extension are described as untyped, their values as "primitive types, or arrays of primitive types", and the examples show strings and booleans.

| | Who defines the property | Where its type comes from | Searchable |
|---|---|---|---|
| Custom WebDAV property | nobody | `xsi:type` on the value | no |
| Open extension | nobody | the JSON value, and for what JSON cannot express `@odata.type` next to it | no |
| Schema extension | an administrator, in the configuration | the definition | yes |

JSON only has strings, numbers and booleans. For a date or a 64 bit integer the writer adds the type as an OData annotation: `"due": "2026-10-01", "due@odata.type": "#Date"`. Microsoft Graph does not do this for open extensions, it is part of this proposal.

### A further use: mapping extracted metadata

An idea, not built anywhere. The search service sends every file to Apache Tika, which returns its metadata as keys and values. The facets use a fixed handful of those keys. Tika returns many more: the custom document properties of an office file, the keywords of a PDF, the XMP fields of an image. A configuration could map such a key to a custom property, so that an installation makes the metadata of its own documents visible and searchable without a change to the code.

A Word document with the custom property `ProjectNumber` comes back from Tika with the key `custom:ProjectNumber` and the value `4711`. A mapping entry names the key of Tika and the metadata key to store the value under, in full, so that any custom property can be a target. The format is not decided here, it could look like this:

```yaml
- source: "custom:ProjectNumber"
  target: "http://opencloud.eu/ns/extensions/contoso_project/number"
```

Naming an extension and a property instead would only be a shorter way to write the same key:

```yaml
- source: "custom:ProjectNumber"
  extension: contoso_project
  property: number
```

### The problem

The prototypes store their values in different ways, and each had to solve the same question on its own: how does a service know that a stored `5` is a number? This record decides whether we want all three, where the type of a value lives, how a value written over WebDAV looks in the Graph API and the other way round, and which service has to know what.

## Decision Drivers

- A value written over one protocol should be the same value over the other, property by property.
- Existing metadata must stay valid without a migration.
- No change to the CS3 APIs.
- No breaking change to the search index (see ADR 0005). Property names that anybody can choose must not become index fields.
- Where possible, an app should work without an administrator preparing the server for it.
- One way to store a value, not one per feature.

## Considered Options

### A. May a typed value be stored without a definition?

#### A1: No, only defined properties

Every custom property belongs to a schema extension.

- Good: the type is in the definition. Nothing has to be stored but the value, and the storage stays as it is.
- Good: every property is known to the server, so it can be validated, indexed and documented.
- Bad: an app cannot store a typed value before an administrator has added a definition. A web extension that only wants to attach a status to a file needs a change to the server configuration.
- Bad: a definition is hard to change once it is in use. Each of its properties is a field of the search index, and the index has no migrations: a property cannot change its type without a rebuild of the index, and a removed property leaves its field and its values behind.
- Bad: no open extensions.

#### A2: Yes

An app, or a WebDAV client, writes a property nobody defined, with a type. Schema extensions exist next to it for what has to be validated and searched.

- Good: an app works on any installation.
- Good: lightweight. A property that is not indexed can be added, retyped and removed at any time, the only state is the value on the file.
- Bad: the type has to be stored with the value (group B). Even the smallest form of an open extension, a JSON number, string or boolean, has to tell `5` from `"5"` when it is read back.
- Bad: nothing checks the names. Two apps can use the same extension name.

### B. Where does the type of a value live?

Only relevant with A2.

#### B1: In a second attribute next to the value

The value stays where it is, `user.oc.md.<key>`. A new attribute `user.oc.mt.<key>` holds the name of its type, for example `int64`. No type attribute means string.

- Good: existing data is unchanged and needs no migration.
- Good: the storage does not have to know the types, it stores a name. A new type needs no change to the storage.
- Good: it is how the storage works already. Facets are one attribute per value, and the drivers already tell kinds of attributes apart by a prefix (`user.oc.md.` for metadata, `user.oc.grant.` for a grant).
- Good: no change to the CS3 APIs. The types travel as a map from key to type name in the `Opaque` field of the `SetArbitraryMetadataRequest` and of the `ResourceInfo` a `Stat` returns.
- Bad: a value and its type are two attributes. The storage driver has to write them under its metadata lock of the file, so that two writers cannot leave the value of one with the type of the other.
- Bad: the interface of the storage drivers gets a parameter for the types.

#### B2: One JSON object per extension

The whole extension is the value of one attribute: `{"priority": 5, "due": "2026-10-01"}`.

- Good: no change to the storage or to the CS3 messages.
- Bad: WebDAV sees one property that holds JSON text. To read or write a single value, the WebDAV service has to learn that format, and then it needs the same code for parsing and checking typed values as B1.
- Bad: lost updates. The storage drivers merge a write into the existing metadata per attribute, so two clients that write two different properties at the same time both succeed today. With one object each client reads it, changes it and writes it back, and the last one wins.
- Bad: JSON has no integer, date or binary type, so the object needs type annotations of its own for anything but number, string and boolean.

#### B3: A prefix in the value

The value carries its type: `n:5`.

- Good: no change to the storage or to the CS3 messages.
- Bad: every reader has to know the encoding. One that does not, an existing WebDAV client for example, shows the prefix as part of the value.
- Bad: an existing value that happens to start with `n:` cannot be told from an encoded one.

### C. Which types?

Only relevant with A2. A type name that was stored once has to be understood forever, so types can be added later and not removed.

#### C1: What JSON has

String, number, boolean, as the examples of Microsoft show for open extensions.

- Good: three types, no annotation needed in the Graph API.
- Bad: a date, an integer above 2^53, a decimal and bytes are strings or lose precision.

#### C2: Every type that XML Schema and OData share

`boolean`, `int64`, `int32`, `int16`, `int8`, `uint8`, `double`, `float`, `decimal`, `dateTime`, `date`, `time`, `duration`, `binary`, lists of them, and a position (`geoCoordinates`).

- Good: WebDAV names its types with XML Schema (`xs:long`), the Graph API with OData (`Edm.Int64`). A type both have keeps its meaning whichever protocol reads or writes it.
- Bad: fourteen names to support forever, several without a known use.

#### C3: A core of C2

`boolean`, `int64`, `double`, `decimal`, `dateTime`, `date`, `binary`, lists of them, and `geoCoordinates`.

- Good: covers the uses we know. The narrow number types, `time` and `duration` can follow when somebody needs them.
- Bad: a client that wants an `int32` gets an `int64`.

### D. Are a custom WebDAV property and an open extension the same data?

#### D1: Yes

An extension is a WebDAV namespace. The property `priority` of the extension `com.example.project` is the WebDAV property `priority` in the namespace `http://opencloud.eu/ns/extensions/com.example.project`. Both protocols read and write the same attribute.

- Good: one store, and no code that converts between two.
- Bad: the Graph API shows only properties of that namespace. A WebDAV property in another namespace is not an extension.

#### D2: No

Extensions are stored where WebDAV does not show them.

- Good: each protocol can change without regard for the other.
- Bad: a desktop or mobile client that speaks WebDAV cannot read what a web app wrote over the Graph API.

### E. Who checks a write to a schema extension?

A definition is only worth something if nothing can store a value that breaks it.

#### E1: Every service that writes reads the definitions

The Graph service and the frontend service, which serves WebDAV, read the same configuration files and check a write against them.

- Good: the storage stays unaware of the definitions.
- Bad: the same files have to reach several services, also when they run on different machines.

#### E2: The storage provider checks

- Good: one place checks every write, whoever sends it.
- Bad: reva has to know the definitions, and the storage is no longer unaware of the types.

#### E3: WebDAV cannot write a defined property

- Good: one service checks, no shared files.
- Bad: against the first decision driver.

### F. What is indexed?

#### F1: Only schema extensions

A defined property has a known name and type. It gets a field in the search index and a key in the query language (KQL), for example `contoso_project.priority>2`.

- Good: the index only has fields an administrator chose.
- Bad: a value of an open extension cannot be searched.

#### F2: Every custom property

- Good: everything can be searched.
- Bad: every name anybody writes becomes an index field. The field mapping of the index grows without limit, and the same name with a number on one file and a date on another cannot be one field.

### G. What can extracted metadata be mapped to?

#### G1: Defined properties only

- Good: the type comes from the definition, and the value is searchable.
- Bad: an administrator writes a definition and a mapping, also for a value that only has to be shown.

#### G2: Any metadata key

A mapping entry names the full key. When the key belongs to a schema extension, the type comes from its definition and the value is searchable. For any other key the entry names the type, and the value is stored like one a client wrote: it shows up as an open extension when the key is in the extensions namespace, and as a custom WebDAV property in any case.

- Good: the most flexible. One mechanism covers defined and undefined targets, and nothing new is needed to read the values.
- Bad: for an undefined target the type has to be stored with the value (group B), because the services that read it do not have the mapping.

## Decision Outcome

Proposed, to be decided in the review of this record:

| | Proposal | Why |
|---|---|---|
| A | **A2**: typed values without a definition are allowed | An app that attaches a status to a file should not need an administrator first. Schema extensions stay for what has to be validated and searched. |
| B | **B1**: the type is stored in a second attribute | The only option that gives both protocols single typed values without a format one of them has to learn, and without lost updates. |
| C | **C3**: a core of the shared types | Types can be added, not removed. Open: the prototype [#4493](https://github.com/opencloud-eu/opencloud/pull/4493) implements C2. |
| D | **D1**: the same data | It is the point of the whole exercise. |
| E | **E1**: every writing service reads the definitions | Keeps the storage unaware. The prototype [#4316](https://github.com/opencloud-eu/opencloud/pull/4316) already does this. |
| F | **F1**: only schema extensions are indexed | Follows from ADR 0005. |
| G | **G2**: any metadata key | The same store serves both: a defined target is searchable, an undefined one is shown. Open. |

B and C only matter because of A2. With A1 the type of every value is in a definition, typed storage is not needed, and open extensions are dropped:

| Use | Does it need the type in the storage? |
|---|---|
| Open extensions | Yes, for everything. |
| Typed custom WebDAV properties on their own | Yes. The server does nothing with the type but check the value and return it. |
| Mapped extracted metadata | For a target without a definition, so that the services that read the value know its type without the mapping. For a defined target no. |
| Schema extensions | No. The definition has the type. A stored type only spares a reader the lookup. |

With these decisions the three ways are layers of one store and not three features:

- A **custom WebDAV property** is a value with an optional type.
- An **open extension** is how the Graph API shows the properties of one WebDAV namespace.
- A **schema extension** is an open extension whose names and types are defined, checked on every write, and indexed.

### One property over both protocols

What follows is prototyped in [#4493](https://github.com/opencloud-eu/opencloud/pull/4493) and [#4312](https://github.com/opencloud-eu/opencloud/pull/4312) for open extensions. The part on schema extensions is proposed and differs from the prototype [#4316](https://github.com/opencloud-eu/opencloud/pull/4316) where noted.

A WebDAV client sets a priority:

```xml
PROPPATCH /dav/spaces/{drive-id}/report.txt

<d:propertyupdate xmlns:d="DAV:" xmlns:p="http://opencloud.eu/ns/extensions/com.example.project"
                  xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance" xmlns:xs="http://www.w3.org/2001/XMLSchema">
  <d:set><d:prop><p:priority xsi:type="xs:long">5</p:priority></d:prop></d:set>
</d:propertyupdate>
```

The storage holds two attributes on the file:

```
user.oc.md.http://opencloud.eu/ns/extensions/com.example.project/priority = 5
user.oc.mt.http://opencloud.eu/ns/extensions/com.example.project/priority = int64
```

The Graph API returns it as an open extension. `priority@odata.type` is the way of OData to give the type of a property that has no declared one. It is only sent where JSON alone does not say it: a JSON number without it is a `double`.

```http
GET /graph/v1beta1/drives/{drive-id}/items/{item-id}/extensions/com.example.project

{"extensionName": "com.example.project", "priority": 5, "priority@odata.type": "#Int64"}
```

A `PATCH` of that extension over the Graph API changes the same two attributes, and the next `PROPFIND` returns the new value with `xsi:type="xs:long"`.

**Names.**

| | WebDAV | Graph API |
|---|---|---|
| Open extension | property `priority` in the namespace `http://opencloud.eu/ns/extensions/com.example.project` | member `priority` of the extension `com.example.project` in the `extensions` of the driveItem |
| Schema extension | property `priority` in the namespace `http://opencloud.eu/ns/extensions/contoso_project` | member `priority` of the property `contoso_project` of the driveItem |
| Any other custom WebDAV property | property in its own namespace | not visible |

The name of an open extension is a reversed domain name (`com.example.project`), the id of a schema extension has no dot (`contoso_project`), so the two cannot collide. A property name is letters and digits. A WebDAV property in the extensions namespace whose name does not fit these rules is stored, and the Graph API leaves it out.

**Types**, for C3.

| Stored type name | WebDAV `xsi:type` | Graph API `@odata.type` | JSON value |
|---|---|---|---|
| none | none or `xs:string` | none | string |
| `boolean` | `xs:boolean` | none | boolean |
| `double` | `xs:double` | none | number |
| `int64` | `xs:long` | `#Int64` | number |
| `decimal` | `xs:decimal` | `#Decimal` | number |
| `dateTime` | `xs:dateTime` | `#DateTimeOffset` | string |
| `date` | `xs:date` | `#Date` | string |
| `binary` | `xs:base64Binary` | `#Binary` | string |
| `int64[]` and so on | `oc:list` with one `oc:item` per value, each with its `xsi:type` | `#Collection(Int64)` | array |
| `geoCoordinates` | `oc:geoCoordinates` with `oc:latitude`, `oc:longitude`, `oc:altitude` | `#microsoft.graph.geoCoordinates` | object |

RFC 4316 has no lists and no positions. `oc:list`, `oc:item` and `oc:geoCoordinates` are new elements of the OpenCloud namespace.

**Rules for an open extension.**

- The writer names the type. The server checks the value against it and stores both, or refuses the write.
- What one protocol wrote, the other returns with the same type.
- A write that names no type stores a string and removes a type stored before.
- A stored value that does not fit its stored type, or whose type the server does not know, is returned as a string by both protocols.

**Rules for a schema extension.**

- The definition names the type. Both protocols check a write against it.
- A write that names no type is read as the defined type: `<p:priority>5</p:priority>` and `"priority": 5` both store the integer 5.
- A write that names another type than the defined one is refused. (The prototype takes the type from the definition and ignores the one in the request.)
- A property the definition does not have is refused.
- The type is stored as for an open extension. When a definition is removed, its values stay readable.

**Errors.** A `PROPPATCH` with an invalid property answers 422 for it and 424 (failed dependency) for the other properties of the request, and writes nothing. The Graph API refuses the request with 400.

### Consequences

- Open extensions on a driveItem follow the beta version of Microsoft Graph, which has no update or delete for them and no types beyond those of JSON. Updating and deleting an extension, `@odata.type` on a property, and schema extensions on a driveItem are our own use of the pattern.
- A custom WebDAV property without a type is stored with its XML escaping today: `a & b` is stored as `a &amp; b`. The Graph API would return that text. For a string to be the same over both protocols the storage has to hold the unescaped text, and that changes what existing WebDAV clients get back. It needs a pull request of its own.
- A schema extension is a commitment and an open extension is not. A defined property adds a field to the search index, which has no migrations: the definition can get new properties, but the type of an existing one cannot change without a rebuild of the index, and removing one leaves its field and values in place. An open extension has no state but the values on the files. So what an app tries out, or only needs to store and show, belongs in an open extension, and a definition is for what an installation wants to search and keep. Microsoft Graph has the same rule for its schema extensions: "Any updates to a schema extension should always only be additive and non-breaking."
- A value in the search index is a copy. It has to follow every change of the property. An event for a change of arbitrary metadata does not exist yet.
- Returning custom properties with search hits needs either one field in the index that is stored and not indexed, or one request to the storage per hit.

### Not decided here

- Who may write an extension. Today everybody who may upload to a file may set its arbitrary metadata, and the values are shared by all users of the file. The prototypes keep that.
- Limits: how many extensions and properties per file, and how large a value. Microsoft Graph has 100 extensions per item, five per app and 50 KB per extension.
- What happens to custom metadata when a file is copied, when a version is restored, and in the trash bin. Today a version does not carry arbitrary metadata and a WebDAV `COPY` does not copy it.
- Which value wins when a user changes a mapped property and the file is extracted again.
- Whether the facets should become schema extensions.

### Implementation Steps

1. Typed arbitrary metadata in the storage and typed custom properties in WebDAV ([#4493](https://github.com/opencloud-eu/opencloud/pull/4493)).
2. Open extensions in the Graph API ([#4312](https://github.com/opencloud-eu/opencloud/pull/4312), specification in [libre-graph-api#35](https://github.com/opencloud-eu/libre-graph-api/pull/35)).
3. Store custom WebDAV properties without a type unescaped.
4. Schema extensions from configuration files, checked by every writing service ([#4316](https://github.com/opencloud-eu/opencloud/pull/4316), specification in [libre-graph-api#93](https://github.com/opencloud-eu/libre-graph-api/pull/93)).
5. Index fields and KQL keys for schema extensions.
6. A configurable mapping of extracted metadata to custom properties.
7. Custom properties in search hits.

## References

- [RFC 4316: Datatypes for WebDAV Properties](https://www.rfc-editor.org/rfc/rfc4316)
- [OData JSON Format 4.01](https://docs.oasis-open.org/odata/odata-json-format/v4.01/odata-json-format-v4.01.html)
- [Microsoft Graph: add custom data to resources using extensions](https://learn.microsoft.com/en-us/graph/extensibility-overview)
- [Microsoft Graph: schemaExtension](https://learn.microsoft.com/en-us/graph/api/resources/schemaextension?view=graph-rest-1.0)
- [Microsoft Graph beta: openTypeExtension](https://learn.microsoft.com/en-us/graph/api/resources/opentypeextension?view=graph-rest-beta)
- [ADR 0005: Unified search index mapping](0005-unified-search-index-mapping.md)

---
title: "11. Custom Metadata on Files"
---

* Status: proposed
* Deciders: @dschmidt
* Date: 2026-12-28

Reference: [#4493](https://github.com/opencloud-eu/opencloud/pull/4493), [#4312](https://github.com/opencloud-eu/opencloud/pull/4312), [#4316](https://github.com/opencloud-eu/opencloud/pull/4316), [libre-graph-api#35](https://github.com/opencloud-eu/libre-graph-api/pull/35), [libre-graph-api#93](https://github.com/opencloud-eu/libre-graph-api/pull/93)

## Context and Problem Statement

Apps and users want to attach their own metadata to a file: a status, a priority, a due date, a customer, a place. There are three proposals for this, each with a draft pull request, and so far they were treated as competing. This record proposes how they fit together.

### What exists today

**Custom WebDAV properties.** Next to the properties the server computes, such as the size or the ETag, a client can set any property of its own on a file with `PROPPATCH` and read it with `PROPFIND`. The server only stores it and gives it no meaning. (RFC 4918 calls the first kind live and the second kind dead properties.) The storage keeps it as arbitrary metadata (the `ArbitraryMetadata` of a CS3 resource), which the storage drivers (decomposedfs, posix) write as one extended attribute per property: `user.oc.md.<namespace>/<name>`. The value is text, nothing says whether `5` is a number. These properties are not indexed, and the Graph API does not return them.

**Facets** (`audio`, `image`, `location`, `photo` of a driveItem). The search service extracts them from the file and writes them as arbitrary metadata too, one key per field (`libre.graph.audio.artist`). Their fields and types are fixed in the code, as the types of the Libre Graph SDK that every service compiles in. They are indexed and searchable. This record does not change them.

### Three proposals

None of the following is in OpenCloud today. Each is a draft pull request with a working prototype.

**Typed custom WebDAV properties.** RFC 4316 lets a client name the type of the value of a custom property with `xsi:type`. Prototyped in [#4493](https://github.com/opencloud-eu/opencloud/pull/4493).

```xml
<x:priority xmlns:x="http://example.org/ns" xsi:type="xs:double">5</x:priority>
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
| Open extension | nobody | the JSON value | no |
| Schema extension | an administrator, in the configuration | the definition | yes |

### A further use: mapping extracted metadata

An idea, not built anywhere. The search service sends every file to Apache Tika, which returns its metadata as keys and values. The facets use a fixed handful of those keys. Tika returns many more: the custom document properties of an office file, the keywords of a PDF, the XMP fields of an image. A configuration could map such a key to a custom property, so that an installation makes the metadata of its own documents visible and searchable without a change to the code.

A Word document with the custom property `Customer` comes back from Tika with the key `custom:Customer` and the value `Miller`. A mapping entry names the key of Tika and the metadata key to store the value under, in full, so that any custom property can be a target. Naming an extension and a property instead is only a shorter way to write the same key. The option `metadata_mapping` does not exist and its format is not decided here, in the configuration of the search service it could look like this:

```yaml
# opencloud.yaml
search:
  extractor:
    type: tika
    tika:
      tika_url: http://tika:9998
      metadata_mapping:
        # the full metadata key: any custom property can be a target
        - source: "custom:Customer"
          target: "http://opencloud.eu/ns/extensions/contoso_project/customer"
        # the same for the property "due" of the same extension, written shorter
        - source: "custom:Due"
          extension: contoso_project
          property: due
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

This is the question the others depend on.

| | Good | Bad |
|---|---|---|
| **A1: No.** Every custom property belongs to a schema extension. | The type is in the definition, the storage stays as it is. Everything can be validated and indexed. | An app needs a change to the server configuration before it can store anything. A definition is hard to change once in use (see Consequences). No open extensions. |
| **A2: Yes.** A client writes a property nobody defined, with a type. Schema extensions exist next to it. | An app works on any installation. Such a property can be added, retyped and removed at any time. | The type has to be stored with the value (B). Nothing checks the names. |

### B. Where does the type of a value live?

Only relevant with A2.

| | Good | Bad |
|---|---|---|
| **B1: In a second attribute.** The value stays in `user.oc.md.<key>`, a new `user.oc.mt.<key>` holds the name of its type. No type attribute means string. | Existing data is unchanged. The storage only stores a name and needs no change for a new type. It is how the storage works already: facets are one attribute per value, and the kind of an attribute is told by its prefix. No change to the CS3 APIs: the types travel in the `Opaque` field of the existing messages. | Two attributes per value, which the storage driver has to write under its metadata lock of the file. The interface of the storage drivers gets a parameter. |
| **B2: One JSON object per extension** as the value of one attribute. | No change to the storage. | WebDAV sees one property with JSON text. To handle single values it has to learn that format, and then needs the same parsing and checking as B1. Two clients that write two different properties at the same time both succeed today, because the storage driver merges each write into the metadata under its lock. With one object the service reads it, changes it and writes it back in two requests to the storage, which that lock does not span: the last writer wins. Preventing it needs a conditional write that the CS3 API does not have for metadata, or a storage driver that knows the JSON format. |
| **B3: A prefix in the value**, `n:5`. | No change to the storage. | A reader that does not know the encoding shows the prefix. An existing value that starts with `n:` cannot be told from an encoded one. |

B1 is the only one of the three that is strictly backwards compatible. A value stored today keeps its meaning, and a client that knows nothing about types reads a typed value as the plain text it always got. B2 and B3 change what is stored as the value, so a client that does not know the format reads something else than the value. That is harmless only as long as typed values are confined to a namespace nobody has used yet, such as the one proposed for extensions (D1). The custom properties that clients already use could then never get a type.

### C to F

| Question | Options |
|---|---|
| **C. Which types can a value without a definition have?** A name that was stored once has to be understood forever. | **C1:** what JSON has: string, number, boolean, and lists of them. It is what Microsoft Graph has for open extensions. A date is a string.<br><br>**C2:** every type XML Schema and OData share, fourteen names, and a position. In the Graph API a type JSON cannot express needs an OData annotation next to the property (`"due@odata.type": "#Date"`), which Microsoft Graph does not have for open extensions.<br><br>**C3:** a core of C2: 64 bit integers, decimals, dates, bytes. |
| **D. Are a custom WebDAV property and an open extension the same data?** | **D1:** yes, an extension is a WebDAV namespace and both protocols use the same attribute.<br><br>**D2:** no, each protocol has its own. Simpler, and a WebDAV client cannot read what a web app wrote over the Graph API. |
| **E. Who checks a write to a schema extension?** | **E1:** every service that writes reads the definitions. The same files have to reach several services.<br><br>**E2:** the storage provider. One place, but reva has to know the definitions.<br><br>**E3:** WebDAV cannot write a defined property. |
| **F. Which properties can extracted metadata be mapped to?** | **F1:** only properties of a schema extension. The value gets the type of the definition and can be searched.<br><br>**F2:** any custom property, defined or not. For a property without a definition the value is stored as a string, or as a number or a boolean if the mapping entry says so. It can be read over WebDAV and the Graph API, and not searched. |

## Decision Outcome

Proposed, to be decided in the review of this record: have all three, as layers of one store.

- A **custom WebDAV property** is a value with an optional type.
- An **open extension** is how the Graph API shows the properties of one WebDAV namespace.
- A **schema extension** is an open extension whose names and types are defined, checked on every write, and indexed.

| | Proposal | Why |
|---|---|---|
| A | **A2** | An app that attaches a status to a file should not need an administrator first. |
| B | **B1** | The only option that is backwards compatible for every custom property, and the only one with single typed values in both protocols, no format one of them has to learn, and no lost updates. |
| C | **C1** | The server does nothing with the type of an undefined value but return it, so it only has to keep what a reader cannot tell otherwise: whether `5` is a number or a string. Whoever writes a date can check it before writing. Types can be added later, never removed. |
| D | **D1** | The web client uses the Graph API, the desktop and mobile clients and most third party tools use WebDAV. With two stores a status set in the web is invisible to a sync client, and each new consumer needs a second implementation. With one store whatever writes a value, also the mapping of extracted metadata, is readable over both without further code. |
| E | **E1** | Keeps the storage unaware of the definitions. |
| F | **F2** | An installation can show a value from its documents without writing a definition first, and add the definition when it wants to search it. Open. |

B and C exist only because of A2. With A1 typed storage ([#4493](https://github.com/opencloud-eu/opencloud/pull/4493)) is not needed and open extensions ([#4312](https://github.com/opencloud-eu/opencloud/pull/4312)) are dropped, because the type of a value is stored for whoever has no definition to look it up in:

- open extensions and typed custom WebDAV properties: always
- mapped metadata: when the target has no definition
- schema extensions: never

### Consequences

- Open extensions on a driveItem follow the beta version of Microsoft Graph, which has no update or delete for them. Updating and deleting an extension, and schema extensions on a driveItem, are our own use of the pattern.
- A custom WebDAV property without a type is stored with its XML escaping today: `a & b` is stored as `a &amp; b`. The Graph API would return that text. For a string to be the same over both protocols the storage has to hold the unescaped text, and that changes what existing WebDAV clients get back. It needs a pull request of its own.
- A schema extension is a commitment and an open extension is not. A defined property adds a field to the search index, which has no migrations: the definition can get new properties, but the type of an existing one cannot change without a rebuild of the index, and removing one leaves its field and values in place. An open extension has no state but the values on the files. So what an app tries out, or only needs to store and show, belongs in an open extension, and a definition is for what an installation wants to search and keep. Microsoft Graph has the same rule for its schema extensions: "Any updates to a schema extension should always only be additive and non-breaking."
- Only schema extensions are indexed: each defined property gets a field in the search index and a key in KQL (`contoso_project.priority>2`). A value nobody defined is never indexed. This is not up for decision, it follows from the decision drivers: a field per name that anybody can write would grow the index without limit.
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

## Appendix: one property over both protocols

What follows is prototyped in [#4493](https://github.com/opencloud-eu/opencloud/pull/4493) and [#4312](https://github.com/opencloud-eu/opencloud/pull/4312) for open extensions. The part on schema extensions is proposed and differs from the prototype [#4316](https://github.com/opencloud-eu/opencloud/pull/4316) where noted.

A WebDAV client sets a priority:

```xml
PROPPATCH /dav/spaces/{drive-id}/report.txt

<d:propertyupdate xmlns:d="DAV:" xmlns:p="http://opencloud.eu/ns/extensions/com.example.project"
                  xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance" xmlns:xs="http://www.w3.org/2001/XMLSchema">
  <d:set><d:prop><p:priority xsi:type="xs:double">5</p:priority></d:prop></d:set>
</d:propertyupdate>
```

The storage holds two attributes on the file:

```
user.oc.md.http://opencloud.eu/ns/extensions/com.example.project/priority = 5
user.oc.mt.http://opencloud.eu/ns/extensions/com.example.project/priority = double
```

The Graph API returns it as an open extension, as a JSON number. Without the stored type it could only return the string `"5"`.

```http
GET /graph/v1beta1/drives/{drive-id}/items/{item-id}/extensions/com.example.project

{"extensionName": "com.example.project", "priority": 5}
```

A `PATCH` of that extension over the Graph API changes the same two attributes, and the next `PROPFIND` returns the new value with `xsi:type="xs:double"`.

### Names

| | WebDAV | Graph API |
|---|---|---|
| Open extension | property `priority` in the namespace `http://opencloud.eu/ns/extensions/com.example.project` | member `priority` of the extension `com.example.project` in the `extensions` of the driveItem |
| Schema extension | property `priority` in the namespace `http://opencloud.eu/ns/extensions/contoso_project` | member `priority` of the property `contoso_project` of the driveItem |
| Any other custom WebDAV property | property in its own namespace | not visible |

The name of an open extension is a reversed domain name (`com.example.project`), the id of a schema extension has no dot (`contoso_project`), so the two cannot collide. A property name is letters and digits. A WebDAV property in the extensions namespace whose name does not fit these rules is stored, and the Graph API leaves it out.

### Types

For C1.

| Stored type name | WebDAV `xsi:type` | JSON value in the Graph API |
|---|---|---|
| none | none or `xs:string` | string |
| `boolean` | `xs:boolean` | boolean |
| `double` | `xs:double` | number |
| `string[]`, `boolean[]`, `double[]` | `oc:list` with one `oc:item` per value, each with its `xsi:type` | array |

RFC 4316 has no lists. `oc:list` and `oc:item` are new elements of the OpenCloud namespace.

A date, a large integer or bytes are strings, and the writer is responsible for their form. A further type would be one more row here, and in the Graph API an OData annotation next to the property.

### Rules for an open extension

- The writer names the type. The server checks the value against it and stores both, or refuses the write.
- What one protocol wrote, the other returns with the same type.
- A write that names no type stores a string and removes a type stored before.
- A stored value that does not fit its stored type, or whose type the server does not know, is returned as a string by both protocols.

### Rules for a schema extension

- The definition names the type. Both protocols check a write against it.
- A write that names no type is read as the defined type: `<p:priority>5</p:priority>` and `"priority": 5` both store the integer 5.
- A write that names another type than the defined one is refused. (The prototype takes the type from the definition and ignores the one in the request.)
- A property the definition does not have is refused.
- The value is stored as for an open extension, with the nearest type of the table above. When a definition is removed, its values stay readable.

### Errors

A `PROPPATCH` with an invalid property answers 422 for it and 424 (failed dependency) for the other properties of the request, and writes nothing. The Graph API refuses the request with 400.

## References

- [RFC 4316: Datatypes for WebDAV Properties](https://www.rfc-editor.org/rfc/rfc4316)
- [Microsoft Graph: add custom data to resources using extensions](https://learn.microsoft.com/en-us/graph/extensibility-overview)
- [Microsoft Graph: schemaExtension](https://learn.microsoft.com/en-us/graph/api/resources/schemaextension?view=graph-rest-1.0)
- [Microsoft Graph beta: openTypeExtension](https://learn.microsoft.com/en-us/graph/api/resources/opentypeextension?view=graph-rest-beta)
- [ADR 0005: Unified search index mapping](0005-unified-search-index-mapping.md)

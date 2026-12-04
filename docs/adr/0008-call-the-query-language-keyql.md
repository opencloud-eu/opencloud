---
title: "8. Call the Query Language KeyQL"
---

* Status: proposed
* Deciders: @aduffeck, @butonic, @dschmidt
* Date: 2026-12-03

Reference: raised in https://github.com/opencloud-eu/opencloud/pull/3212

## Context and Problem Statement

OpenCloud search takes its queries in Microsoft's Keyword Query Language. We call it KQL everywhere: the `pkg/kql` package, comments, the description of `SEARCH_QUERY_TEMPLATE`, the search README.

Microsoft documented the language as "Keyword Query Language (KQL)" for years, the syntax reference carried that name at least since it moved from MSDN in 2017. On 2025-09-30 the [syntax reference](https://learn.microsoft.com/en-us/sharepoint/dev/general-development/keyword-query-language-kql-syntax-reference) was renamed to "Keyword Query Language (KeyQL)" ([SharePoint/sp-dev-docs#10416](https://github.com/SharePoint/sp-dev-docs/pull/10416), followed by #10419 for the table of contents). The page keeps its URL, which still ends in `kql-syntax-reference`. The Microsoft Graph documentation of the search API still says KQL (checked 2026-12-03).

The pull requests give no reason. KQL is also the short form of the unrelated Kusto Query Language, which is the likely one.

Our name and the name of the specification we point to no longer match, and the two spellings have started to appear side by side in our discussions.

## Decision Drivers

* A reader who follows our link to the specification should find the name we use.
* The name should not be mistaken for the Kusto Query Language.
* The change should not break anything for users or administrators.

## Considered Options

### Option 1: Keep KQL

* Good: no work, and the Microsoft Graph documentation still uses it.
* Bad: we stay on a name the specification has left, and that is shared with another, better known language.

### Option 2: Call it KeyQL (chosen)

* Good: the same name as the specification.
* Good: unambiguous.
* Bad: existing names have to be changed, and for a while both spellings exist in the code base.

## Decision Outcome

Chosen option: 2. We call the language KeyQL. It is the same language under its newer name.

No configuration key and no API field carries the name, so the rename does not change an interface. It touches documentation, comments, descriptions and package names.

### Implementation Steps

1. New text uses KeyQL from now on.
2. Rename KQL to KeyQL in documentation, comments and descriptions, and say once in the search README that the language was called KQL.
3. Rename the packages, `pkg/kql` first, in pull requests of their own.

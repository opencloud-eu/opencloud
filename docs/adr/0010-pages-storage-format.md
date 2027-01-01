---
title: "10. Storage format for Pages: Tiptap JSON as default, Markdown as supported format"
---

* Status: proposed
* Deciders: [@tbsbdr, @TODO-benedikt, @TODO]
* Date: 2026-12-22

Reference: TODO (Pages epic / issue)

![Weighted feature share vs. portability of the considered formats](assets/0010/pages-format-scatter.svg)

![Feature matrix: 38 features weighted by priority and 4 portability criteria per format](assets/0010/pages-format-matrix.svg)

## Context and Problem Statement

Pages is the OpenCloud app for collaborative knowledge management. A Page is a
file inside a space, so folders, shares, guest access, public links and
desktop sync apply to it like to any other file. Pages are edited with
Tiptap (ProseMirror). Collaboration runs on Yjs: the document is converted to
ProseMirror, turned into a Y.Doc, synced through the Yjs server and converted
back to the target format on save.

Today the web text editor (`web-app-text-editor`) creates Pages as `.ocnote`
files ("Note"), stored as Tiptap JSON. It also opens `.md`, `.markdown`,
`.txt` and others.

We need to settle the default storage format, because it is a path
dependency: every Page created now will exist in this format, and changing it
later means a data migration. The question keeps coming back ("what about
Markdown?") at roughly every product discussion and at every conference talk.
This ADR records the decision and the reasons so we stop reopening it without
new arguments.

The core tension is between two product promises:

1. **Independence / no lock-in.** Users can take their files and work with
   them elsewhere, ideally with any text editor.
2. **A complete rich-text experience.** Users expect what Confluence, Notion
   or Word give them: complex tables, colored text and highlights, status
   colors, text flowing around images, comments, mentions, callouts.

The options form a spectrum from plain Markdown (maximum portability, few
features) to Tiptap JSON (full features, soft lock-in).

## Decision Drivers

* **No data loss in our own editor.** Everything a user can create in Pages
  must survive save and reload, including during real-time collaboration.
* **Feature set users expect** from a modern collaborative editor, so Pages
  can be a real alternative to "dead-tree" office documents for knowledge
  work.
* **No lock-in / openness**, a core promise of OpenCloud: open, documented
  formats, plus export into widely used formats.
* **Readability outside OpenCloud**, with plain editors, Markdown tools and AI
  tooling.
* **Compatibility and migration**, especially with Nextcloud (Text /
  Collectives), which also uses Tiptap.
* **Maintenance effort.** Every conversion layer between ProseMirror and the
  stored format has to be written, tested and maintained by us.

## Facts that shaped the decision

* **GFM** ([spec 0.29-gfm, 2019](https://github.github.com/gfm/)) is a strict
  superset of CommonMark with five extensions: tables, task lists,
  strikethrough, extended autolinks and a raw-HTML tag filter. Table cells
  hold inline content only: no block content and no merged cells. There is
  no syntax for colors, highlights, footnotes, callouts, attributes or
  comments. Raw HTML is allowed, but Markdown inside an HTML block is only
  parsed after a blank line, which makes Markdown with embedded HTML fragile
  to edit by hand.
* **Nextcloud Text** (as of 2026-12) parses Markdown with `markdown-it` in
  CommonMark mode (`html: false`), enables GFM tables, strikethrough and task
  lists, and adds its own extensions: `==highlight==`, `__underline__`
  (conflicts with CommonMark, where it means bold), `::: info|warn|error|success|question`
  callouts, `<details>`, footnotes, comments, TeX math, `[[wiki links]]`,
  mentions, YAML front matter, image figures and multiline tables without
  rowspan. It is a Nextcloud-specific dialect, not plain GFM. It cannot store
  colors, merged cells or complex tables either.
* **"ProseMirror JSON" is not one format.** ProseMirror only defines a JSON
  tree of nodes and marks. Node and mark names (`strong` vs. `bold`,
  camelCase vs. snake_case) and attributes are defined by each editor's
  schema. Our files are therefore Tiptap- and Pages-specific.
* Sortable tables are a presentation feature (client-side JavaScript), not a
  property of the stored data.
* **Feature matrix** ([matrix](assets/0010/pages-format-matrix.svg) and
  [scatter plot](assets/0010/pages-format-scatter.svg) above, 2026-12-22): 38 features
  that Notion and Confluence users know, weighted by priority, plus 4
  portability criteria (any text editor, common tools, open spec, Git diff),
  combined 50 : 50. Markdown + HTML scores 85 % (83 % features, portability
  3½ of 4), HTML 77 %, GFM 71 %, Tiptap JSON 49 % (85 % features,
  portability ½ of 4). Tiptap JSON is rated on what ProseMirror/Tiptap can
  express with official extensions; features that need a custom node count
  as partial. The matrix does not score editing without loss in Pages.

## Considered Options

### Option 1: Plain Markdown (CommonMark) as default

* Good: maximum portability, readable and editable anywhere, AI-friendly.
* Bad: no tables, colors, comments, callouts, mentions or image layout. Far
  below what users expect from a knowledge tool.

### Option 2: GFM as default

* Good: well specified and widely supported (GitHub, GitLab, Joplin,
  Obsidian, VS Code, …). Tiptap can parse and serialize it.
* Bad: still no colors, no merged cells or block content in tables, no
  comments, footnotes or callouts. Every missing feature needs either
  dropping the feature or a custom extension.

### Option 3: Markdown dialect compatible with Nextcloud as default

CommonMark + GFM parts + Nextcloud's extensions, possibly proposed together
with Nextcloud and others (OpenProject, …) as a shared "collaborative
Markdown" standard.

* Good: compatibility with Nextcloud, easier migration in both directions, a
  chance to set a de-facto standard where none exists.
* Bad: it is still a custom dialect: other tools render it only partly.
  `__underline__` breaks CommonMark semantics. It inherits Nextcloud's path
  dependencies. It still lacks colors, merged cells and image layout.
  Standardization depends on Nextcloud's interest, which is unclear while
  Nextcloud pushes Euro-Office for rich documents.

### Option 4: Markdown with embedded HTML for everything beyond GFM

* Good: simple content stays plain Markdown, and anything is expressible.
  Best overall score in the feature matrix: almost the same features as
  Tiptap JSON (83 % vs. 85 %) at much higher portability (3½ vs. ½ of 4).
* Bad: HTML blocks are fragile (blank-line rules, no Markdown inside without
  blank lines). Documents turn into hard-to-edit HTML soup exactly where
  content gets complex. HTML that Tiptap does not model can only be kept as
  an uneditable raw block (as the Pages Markdown mode does today), so Pages
  needs a defined HTML subset. Hand-edited files will contain HTML outside
  that subset. Mentions, comments and callouts still need our own
  conventions. A conversion layer between ProseMirror and the file is
  needed.

### Option 5: HTML as default (Confluence approach)

* Good: open standard, rendered by every browser, increasingly produced by AI
  tools.
* Bad: not pleasant to edit by hand. Same problem as option 4 for any HTML
  not created by Pages: it needs a defined subset and a conversion layer.
  Still far more portable than option 6 (portability 3 vs. ½ of 4 in the
  feature matrix).

### Option 6: Tiptap JSON as default (status quo)

* Good: the editor's native format, so storage is lossless for every
  supported feature. No conversion layer for the primary format. The full
  feature set is possible: official Tiptap extensions cover most features
  (comments, footnotes, diagrams and page breaks are paid Tiptap Pro
  extensions), and the rest (callouts, status labels, dates, columns, slides)
  can be built as custom nodes. Most features of all options in the feature
  matrix (85 %). Collaboration (Yjs) works on the same model.
  Files that only Pages creates cannot contain content we do not understand.
* Bad: soft lock-in. Editing requires the Pages (Tiptap) editor. There is no
  native desktop editor and no non-web library. The schema is ours, so
  "ProseMirror-compatible" does not mean other ProseMirror editors can read
  it. Every custom node adds to that schema and lowers portability further.
  Lowest portability of all options (½ of 4), 49 % overall in the feature
  matrix. It feels niche and is harder to explain.

### Option 7: GFM for Pages, everything richer goes to the office suite

* Good: very simple and very open.
* Bad: Pages cannot compete with office documents for knowledge work, which
  defeats its purpose of offering a digital-native alternative to
  "dead-tree" documents.

## Decision Outcome

Chosen option: **Option 6: Tiptap JSON stays the default storage format for
Pages.** Markdown (`.md`) remains a fully supported format that users can
open, edit and create, but it is not the default.

Rationale: every Markdown-based option either drops features users expect
or needs own conventions plus a conversion layer between ProseMirror and the
file. Tiptap JSON needs custom nodes too, for features without an official
extension. Building them is no problem, but each one is part of our own
schema and costs portability. The difference is the conversion layer:
with Tiptap JSON, what the editor holds is what is stored.

This is a deliberate trade-off against the feature matrix, where Markdown +
HTML scores best (85 %) and Tiptap JSON scores 49 %, because of its
portability. The matrix does not score editing without loss in Pages. We
weigh that higher than portability, and reduce the lock-in with the measures
below.

### Measures against lock-in (part of this decision)

1. **Publish the format.** Document the Page schema (nodes, marks,
   attributes) as an open, versioned specification, and store a schema
   version in every file so future readers and migrations know what they
   read.
2. **Lossless or best-effort export at any time** to Markdown, HTML, DOCX,
   ODT and PDF, and import from Markdown, DOCX, ODT and PDF. Export to
   Markdown follows CommonMark + GFM; features without a Markdown
   equivalent are rendered as inline HTML or dropped with a documented
   mapping.
3. **Pages are files.** They keep living in the normal folder structure,
   sync with the desktop client and follow the usual shares and permissions.
   There is no second database.
4. **Markdown stays first-class.** Users who prefer Markdown can keep using
   `.md` files in the same editor, accepting the reduced feature set.

### Positive Consequences

* No data loss for anything created in Pages.
* One model for editing, collaboration and storage. No conversion layer for
  the main format.
* Room to grow the feature set (tables, colors, comments, layout) without
  format discussions per feature.

### Negative Consequences

* Page files cannot be edited meaningfully outside Pages. We need a good
  answer to "what about Markdown?" for customers and talks: the published
  spec, export and first-class Markdown support.
* We own the schema and must keep it backward compatible or migrate it.
  Every custom node we add lowers portability further.
* Some features rely on paid Tiptap Pro extensions (comments, footnotes,
  diagrams, page breaks) or must be built by us.
* Compatibility with Nextcloud only covers Markdown, not Pages.

### Implementation Steps


4. Desktop: show Page files as shortcuts that open the web app (like Google
   Docs files). Mobile: evaluate a native integration.
5. Keep the default "new document" action on Page. Keep Markdown creation
   available.

## Open Questions

* Final file extension and MIME type for Pages, and the migration path for
  `.ocnote` or eg. .mdz (container see https://mdzip.org/)
* Exact Markdown export mapping for features without a Markdown equivalent
  (colors, merged cells, comments): inline HTML, a Nextcloud-compatible
  syntax, or dropping them with a warning?


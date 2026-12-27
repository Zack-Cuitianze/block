# Block Documentation

> Local-first Markdown block note-taking app · Ocean Paper design system · Modular open plugin ecosystem

This directory is the single source of truth for **Block** documentation, serving both GitHub browsing and the online documentation site at [docs.block.cooool.top](https://docs.block.cooool.top/) (automatically built via VitePress; Chinese documentation: [中文文档](zh/README.md)).

---

## Documentation Index

### Core References
- **[Design Language & Tokens (DESIGN.md)](../DESIGN.md)**: Ocean Paper color palette, typography and geometry scale, Pluck Switch controls, and Scheme A two-tone icon system.
- **[Project Overview (README.md)](../README.md)** · **[中文 README](../README.zh-CN.md)**: Features, cross-platform downloads, and Apache 2.0 license notice.
- **[Privacy Policy](https://block.cooool.top/en/privacy/)**

### Pasting and editing Markdown

Tables with captions, merged cells or nested tables stay editable as HTML. Block keeps text after nested lists, intentional gaps in list numbering and the outer fence around Markdown examples. Simple tables remain directly editable.

To update every `[guide][source]` link, edit `[source]: https://example.org` in Source. A title can follow the URL or appear on the next line. If a label is defined more than once, the first definition supplies the link and later definitions stay in the note. When you paste into an existing note, conflicting labels get a numeric suffix to keep existing links intact. Copying a selection keeps its references and their definitions.

Type `/h4`, `/h5` or `/h6` to add a heading. Write `text[^1]` and a separate `[^1]: Details` paragraph. While editing, hold ⌘ or Ctrl and click the superscript or footnote number to jump between them.

### Text encoding and custom extensions

The quick editor opens GBK and BOM-less UTF-16 LE and BE files and preserves the encoding when saving. Short files can be ambiguous. If text looks wrong, use **Page actions → Reopen with encoding** for the current tab. Files with extensions registered by a language plugin can be dropped onto the sidebar and opened with syntax highlighting.

### CSV and TSV files

Standalone `.csv` and `.tsv` files open as tables. Double-click or press Enter to edit a cell, or type to overwrite it. Enter saves, Shift+Enter inserts a line break, and Esc cancels. Insert or delete rows and columns from the toolbar or context menu. Drag to select a range to copy, cut, paste or clear. Right-click a column heading to edit its name.

Drag a row handle or column heading to reorder the file. Clicking a heading sorts the view only. Restore the original order to drag rows again. Press ⌘F or Ctrl+F to find and replace cells. The header is included by default. Table and Source share undo and redo.

Block detects commas, tabs, semicolons and pipes. Override the separator in the toolbar if needed. The choice is remembered per file. Quoted fields can contain separators, line breaks and doubled quotes. For example, `001,"A,B"` contains two fields. Use Source for files over 16 MiB, 250,000 rows, 256 columns or 1,000,000 fields, or with at least 1,000,000 separators. CSV code blocks and plugin viewers retain their own preview rules.

### Word and PowerPoint

In a `.docx`, click a heading, paragraph or table cell to edit text. Drag paragraph and table handles to reorder content or drag column dividers to adjust widths. Moving an inline picture makes it float. Drag a corner to resize it. **Paragraph and page layout** includes paragraph insertion and deletion, spacing, indents, page breaks, orientation and margins.

In a `.pptx`, click text to edit it below the canvas. Drag objects to move them or drag the selection handles to resize. Hold Alt to bypass center snapping. Insert text boxes, shapes and tables, paste images, change layers or rotate objects. Drag thumbnails to reorder slides. **Slides and animations** lets you add or delete slides, apply fade transitions or object fades and preview basic effects. **Outline** also lists text hidden behind objects or outside the slide.

Select text to change its font, size, color or emphasis. With no selection the whole paragraph changes. Replacements across styles inherit the first affected run’s style. Press Enter to save, Shift+Enter to insert a line break or Esc to cancel. Switching paragraphs or slides also saves. Dragging saves on release. Undo and redo are available. Press ⌘F or Ctrl+F to find matching paragraphs. If another app changes the file, Block keeps your input and stops the overwrite.

Complex layouts, floating objects, charts and animations may differ from the original. Common charts use data stored in the file. Groups move as a unit. Existing complex animations have an approximate preview. Signed, protected and revision-tracked documents open read-only. Legacy `.doc` and `.ppt` files have text previews. Save an editable `.docx` or `.pptx` text copy to keep the original intact. Copies can include hidden text and omit pictures, charts, speaker notes, macros and original formatting. Use the original app for encrypted files and files larger than 16 MiB or 96 MiB uncompressed. Enabled viewer plugins take precedence.

### Excel workbooks

Signed workbooks open read-only. Open an `.xlsx` file and select a sheet by name. A picker replaces the tabs when they do not fit. Choose **+**, enter a name and press Enter to add a sheet. Double-click a cell to edit, press Enter to save or Esc to cancel. Each sheet keeps its selection and undo history. If another app changes the file, Block keeps local edits and stops the overwrite.

Hidden sheets, rows and columns stay out of view. Protected sheets are read-only. Edit a merged range at its top-left cell. Click the pencil to rename or the trash button to delete a sheet after confirmation. The last visible sheet and sheets still referenced by formulas cannot be deleted.

Type a common formula like `=SUM(B2:B5)` to see the result. Double-click to edit the expression. Currency, percentage and date formatting updates immediately. In a percentage cell, `9` and `9%` both mean 9%. If Block cannot evaluate a formula, it labels any cached result as the last calculation. After cell edits, Block clears stale formula results and asks Excel to recalculate on open. Tools that read only cached results may show blanks until then.

Cut a single formula and paste it on the same sheet to move it. The original stays in place until the paste succeeds. Block keeps selections with multiple formulas or unsafe references intact. Common numeric limits and fixed lists are checked. Use Excel for complex validation rules.

Browse legacy `.xls` sheets and choose **Save as XLSX** to edit a copy. The original stays intact. The copy carries values, cached results, basic formats and merges. Original formulas and macros do not transfer.

The workbook limit is 16 MiB and 96 MiB uncompressed. The table limits above apply to each sheet. Enabled viewer plugins for this format take precedence. CSV and TSV remain single tables.

### Trees and changes

Open `.json`, `.jsonl`, `.ndjson` or `.xml` in Tree view. Expand a branch with its arrow. Select a node to copy the whole fragment or reveal it in Source. JSON Lines retains physical line numbers and skips blank lines. JSON preserves key order and duplicate keys. XML shows attributes, comments and text. Internal entity references stay literal. Block does not load external entities. Use Source for files over 16 MiB, 250,000 nodes or 512 levels of nesting.

Use Tree to locate values in configuration files and edit them in Source. YAML (`.yaml`, `.yml`) keeps documents separate and aliases intact. TOML (`.toml`) follows the file’s sections and key order. JSONC (`.jsonc`) accepts comments. JSON5 (`.json5`) also allows single quotes and unquoted keys, as in `{name: 'Pack',}`. Switching views leaves the file unchanged.

Changes shows unified diffs in `.diff` and `.patch` files with old and new line numbers and signed additions and deletions. Double-click a row or press Enter to jump to the corresponding source line. Use Source for unsupported patches or files over 5 MiB, 200,000 lines or 200 KiB per line. Opening a patch never applies it.

Switch from Tree, Changes or Diagram to Source in the title bar to edit. Tree and Changes retain your place when they can match it after an edit. Press ⌘F or Ctrl+F to search the full text, including collapsed branches. If a preview exceeds a limit or the file cannot be parsed, choose **Open source**.

### Mermaid flowcharts

Standalone `.mmd` and `.mermaid` files and fenced `mermaid` blocks in notes use the native flowchart preview, keeping one shape per node, branch labels and return connections. Standalone diagrams display the title in YAML front matter and ignore renderer configuration. Pan horizontally to inspect wide charts at the editor's normal text size. Switch to Source to edit or inspect the unchanged Markdown. Native preview supports common flowchart directions, node shapes, subgraphs and link styles; click actions are not executed. Unsupported diagram types or graphs beyond 256 KiB, 256 nodes or 512 edges remain available as source. Export formats fall back to source when they cannot faithfully represent diagram semantics.

### Icons and web pages

ICO preview and copy use the largest decodable image and support common PNG and DIB frames. XHTML previews retain the XHTML media type while editing. HTML, XHTML and SVG previews recognize UTF-16 files with a byte order mark.

### Built-in AI and local agents

The custom prompt and MCP servers in Settings → AI Agent → Built-in AI apply only to built-in chats. Paste a Streamable HTTP URL such as `https://example.com/mcp`. Expand Headers to add `Authorization` or `X-API-Key` when required. Headers go in the OS keychain. URLs go in local settings, so keep secrets out of URLs. Enabled servers expose all their tools without further prompts. Tool arguments go to the server and results go to the model provider.

Models discover tools with `searchMCPTools`, following `nextOffset` for more pages. They pass the current turn’s `server` number, `name` and `arguments` to `callMCPTool`. Annotations and plugins use an API provider model. Configure local agents’ prompts and MCP servers in each agent. The composer remembers their model choices separately.

Inline AI sends the instruction, selection or current block (the draft if empty), and up to 1,000 characters immediately before the target. An interrupted or malformed response stops pending tool calls for that round.

- To replace an existing note, pass the `revision` from `readPage` as `expectedRevision` on the corresponding `edit` in `executeBatchPlan`. Block first tries to save pending editor changes. If saving fails or the revision has changed, read the note again and reconcile the differences.
- In plugin mode, `readLocalFile` returns up to 48 KiB per call. While `hasMore` is true, pass `nextByte` as `startByte` and the first page’s `revision` as `expectedRevision`. Concatenate `content` exactly. Byte positions start at 1 and cannot be combined with line ranges. When `partialLine` is true, the next page continues the same line. External agents using `read_note` continue to use `next_offset` and `expected_revision`.

### Plugins

[Development](plugins/README.md) · [Catalog](plugins/catalog.md) · [Capabilities](plugins/00-architecture-and-router.md) · [Workflows](plugins/reference/workflows.md)

### AI Router Spec & LLM Index (Auto-Synced)
- **[plugin-dev-for-ai.md](plugin-dev-for-ai.md)** · **[中文 AI 路由规范](zh/plugin-dev-for-ai.md)** · **[llms.txt](llms.txt)**: Auto-generated by `bun run docs:sync`. Do not edit generated files directly; edit source modules under `docs/plugins/` and `docs/zh/plugins/`, then run `bun run docs:sync`.

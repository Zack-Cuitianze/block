# Block Design Language & Color Specification (Ocean Paper)

> Content-first, compact and restrained, strictly aligned, crisp outlines, globally consistent. This document is the mandatory visual and interaction baseline for the Block desktop MyGo implementation and stays strictly aligned with `internal/theme/theme.go`.

---

## 1. Visual Tone & Restraint Principles

A quiet, compact desktop writing tool: text takes center stage, navigation recedes to the edges, and controls respond on demand. Light mode reads like clean paper; dark mode uses layered neutral graphite. Selection is indicated with a crisp `1px` inner outline (`inset 0 0 0 1px`) paired with a subtle tinted fill—never heavy color blocks, glowing shadows, or gradients.

- **Dedicated views, never stacked**: Settings is a standalone full-window view (left category sidebar `240px`, right card column for the active category). Clicking a category switches to that single page; **never stack all settings categories into one long scrollable page**.
- **Restrained copy**: Settings items and menus keep labels concise while allowing necessary muted gray helper descriptions when an option needs clarification—avoid decorative eyebrow badges or filler slogans. UI baseline text is `13px`, and full Chinese sentences or labels are never smaller than `12px` (`FontSmall`).
- **Crisp, lightweight surfaces**: Inner cards, inputs, and segmented controls use translucent hairline borders, solid neutral fills, and subtle elevation shadows from `internal/theme/elevation.go`; in the Liquid Glass shell, outer slabs and paper cards omit borders and separate by fill and shadow alone (adding borders only under Reduce Transparency or High Contrast). Colored outer glows, heavy drop shadows, and decorative gradients are forbidden.

---

## 2. Ocean Paper Semantic Palette (Aligned with `internal/theme/theme.go`)

All Go MyGo components (`internal/theme/theme.go`) must use these semantic tokens exclusively. Hardcoding off-palette hues (such as deep navy fills or oversaturated blue borders) is prohibited:

| Semantic Role | Token | Ocean Light | Ocean Dark | Usage |
| --- | --- | --- | --- | --- |
| Quiet shell | `shell` | `#f1f1f1` | `#262626` | Top titlebar, segmented track fill, secondary input fill |
| Sidebar surface | `sidebar` | `#fafafa` | `#222222` | Left file tree, standalone settings category sidebar |
| Settings canvas | `settings-bg` | `#f8f8f8` | `#181818` | Settings main content canvas background |
| Reading paper / card | `paper` | `#ffffff` | `#181818` (popover/card `#222222`) | Editor paper, settings group cards, white buttons |
| Menu surface | `menu` | `#ffffff` | `#222222` | Dropdown menus, context menus, popover panels |
| Primary text | `text-primary` | `#111110` | `#d9d9d6` | Headings, body copy, primary form labels |
| Secondary text | `text-secondary` | `#5c5b58` | `#a8a8a5` | Helper info, shortcut hints, inactive tabs |
| Ocean accent | `accent` | `#547dd0` (hover `#456ec2`) | `#779de8` | Caret, text selection, links, drag drop-line, input focus (AI composer focus uses a neutral stroke), switches & accents |
| Duo icon fill | `icon-fill` | `#dcdcd9` | `#474747` | Neutral gray fill surface in the Duo icon system |
| Subtle hover fill | `hover` | `rgba(17,17,16,.05)` | `rgba(255,255,255,.06)` | Hover feedback for list rows, buttons, and menu items |
| Selected surface | `selected` | `rgba(17,17,16,.08)` | `rgba(255,255,255,.10)` | Selected list rows, active chrome buttons, and selected cards |
| Selected outline | `selected-border` | `rgba(0,0,0,.10)` | `rgba(255,255,255,.14)` | `1px` neutral inner outline for selected items distinguished from hover |
| Hairline / card border | `hairline` / `border` | `rgba(17,17,16,.10)` (shell divider `rgba(17,17,16,.08)`) | `rgba(255,255,255,.10)` (shell divider `rgba(255,255,255,.08)`) | Settings card borders and section dividers |
| Button & control border | `btn-border` | `rgba(17,17,16,.15)` | `rgba(255,255,255,.16)` | Secondary buttons, inputs, and keycap borders |
| Code block background | `code-bg` | `#f8f8f6` | `#242424` | Inline code and code block surface |
| Blockquote bar | `quote-bar` | `#dbd9d4` | `#525252` | Left vertical bar for blockquotes |
| Text selection | `selection` | `#cde2fb` (text `#184f95`) | `#2d426b` (text `#9dbcf5`) | Text selection highlight in editor and inputs |

---

## 3. Typography, Weights & Geometry Scale

| Role | Font Stack | Size / Line Height | Weight |
| --- | --- | --- | --- |
| UI & controls | Platform system-first: macOS `system-ui` (SF Pro with OpenType `ss06`, `ss07`) + `PingFang SC`; Windows `Segoe UI` + `Microsoft YaHei UI`; Linux `Cantarell` / `Ubuntu` / `Noto Sans CJK SC`; bundled `JetBrains Mono` as tail symbol patch | `13px / 20px` baseline (`FontBody` / `LineBody`); scale: `FontMicro` `10px`, `FontMeta` `11px / 14px`, `FontSmall` `12px / 16px`, `FontTitle` `15px / 20px`, `FontHeading` `16px / 24px`, `FontPage` `24px / 32px`, `FontDisplay` `32px / 36px` | Regular `400` (body/lists/nav), Control `500` (buttons/emphasis), Title `600` (headings/titles) |
| Settings page title | Same as UI stack | `20px / 28px` (`FontSettingsTitle` / `LineSettingsTitle`) | `600` (`WeightTitle`) |
| Settings card title | Same as UI stack | `15px / 20px` (`FontTitle` / `LineTitle`) | `600` (`WeightTitle`) |
| Editor body | Platform system sans (`system-ui` / `Segoe UI` / `Cantarell`); CJK `PingFang SC` / `Microsoft YaHei`; Serif `LXGW WenKai` / `Songti SC` (never inherits UI `ss06`/`ss07`) | `15px / 24px` (`FontEditor` / `LineEditor`; standard reading measure `672px`–`720px`) | `400` |
| AI panel reading | Same as UI stack | Sidebar `14px / 22px` (`AIChatFont` / `AIChatLine`), fullscreen `16px / 26px` (`AIChatFontFull` / `AIChatLineFull`), independent of the `13px` UI baseline | `400` |
| Monospace code & keycaps | `JetBrains Mono, Menlo, ui-monospace, monospace` | Code `13px–14px`; keycaps `11px / 14px` (`FontMeta` / `LineMeta`) | `400` / `500` (`WeightMono`) |

### Layout & Control Baselines

- **Window & paper card shell**: Default first-launch main window size `1280×800` (`WindowMinW` `760`, `WindowMinH` `560`). The floating paper card uses `theme.RadiusLG` (`10px`) with `theme.Space4` (`4px`) outer margin on the right, bottom, and left when the sidebar is collapsed (`0` on the left when docked).
- **Top bar height**: `36px` (`TitleBarHeight`), with macOS traffic lights vertically centered (`TrafficX` `16`, `TrafficY` `11`) and a `240px` left column aligned with the sidebar.
- **Left sidebar width**: default `240px` (`SidebarDefaultWidth`), resizable `190–420px`; list row height `32px` (`HeightControl`, `2px` gap), radius `theme.RadiusSM` (`6px`), text `FontBody` (`13px`) / `WeightRegular` (`400`) / `LineBody` (`20px`), leading icon `IconRow` (`16px`). In the Liquid Glass shell, the sidebar file tree sits directly on the slab without a group card wrapper, and bottom sidebar buttons render without borders.
- **Default control radius**: Theme default `base.Radius` is `theme.RadiusSM` (`6px`). Radius scale tokens: `RadiusXS` (`4px`), `RadiusBadge` (`5px`), `RadiusSM` (`6px`), `RadiusMD` (`8px`), `RadiusLG` (`10px`), `RadiusXL` (`14px`), `RadiusPill` (`999px`). Liquid Glass surfaces use `RadiusSlab` (`18px`, floating slabs and paper cards), `RadiusMenuG` (`14px`, menus and group cards), and `RadiusListG` (`10px`, sidebar and menu rows).
- **Spacing & line height**: Padding, margins, and gaps use the `theme.Space*` scale (`2 / 4 / 6 / 8 / 10 / 12 / 16 / 20 / 24px`). Interface text pairs each font size with its fixed line height through `FixedLineHeight(theme.Line*)`: `11px` with `14px`, `12px` with `16px`, `13px` with `20px`. Only zoomable note content and code use relative multipliers.
- **Shared states & details**: Disabled controls use `DisabledOpacity` (`0.5`); an item left in place while it is dragged uses `DraggingOpacity` (`0.45`). Vertical separators use `VDivider` (`hairline`), to-do checkboxes use `TodoBox` (`16px`, `RadiusSM`), and filled counters use `CountBadge` (`16px`).
- **Separate facts with tags**: Interface copy never joins facts with a middle dot; put the second fact in a tag instead. Accessibility labels read as the visible name in the interface language, never an internal id.
- **Settings layout & cards**: Left category sidebar (`240px` at a `1280px` window, scaling with window width from `180px`; content keeps `580px`) + right centered card column (`SettingsContentMaxWidth` `880px`, `SettingsRowHeight` `40px`, `SettingsListRowHeight` `44px`) over `paper` (`#ffffff` light / `#181818` dark, matching the editor panel). Section headings sit above recessed warm-neutral group cards (`#f7f7f6` light / `#222222` dark, `theme.RadiusMenuG` `14px`, `0.5px` hairline border) with subtle `0.5px` row dividers inside multi-row cards.
- **Buttons, segmented controls & dialogs**: Primary actions use ink-filled buttons; secondary actions use bordered neutral buttons (`1px solid btn-border`). Segmented controls use a quiet track with a white/paper elevated active item (`theme.RadiusSM`). Modal dialogs use `theme.RadiusXL` (`14px`) containers paired with pill-shaped (`theme.RadiusPill`) action buttons.
- **Three-way provider cards (AI Provider Plan C)**: Keep only **DeepSeek**, **OpenAI Protocol**, and **Claude Protocol** in an equal-width horizontal row; default state `background: shell; border: 1px solid border`; selected state `background: selected; border: 1px solid accent; box-shadow: inset 0 0 0 1px accent`.
- **Global Pluck Switch**: Every boolean switch across the app must call `internal/ui.Switch` / `SwitchWithOptions` / `TogglePill` (never call `ui.SwitchBase` directly from feature packages). All sizes share a lightweight `29×17` track: ON uses a tinted accent fill (`Accent` at 22% opacity) with a `13px` accent knob; OFF uses `SwitchTrackOff` light gray with a `10px` `SwitchKnobOff` gray knob (no knob shadow or stroke). Primary slots (such as plugin settings titlebars) use `SwitchHero` (same track, `44px` hit height) without text status labels or `PluckDivider`. Covers idle, hover, bidirectional press stretch, starting spinner, error red-outline shake, disabled, and keyboard focus ring—zero idle repaints and respects reduced motion.
- **Plugin Titlebar Ghost Actions**: Primary action, retry, running, and `⋯` buttons in plugin settings titlebars (including third-party plugins) are locked by the host to lightweight ghost styling (`HeightChrome` `26px`, radius `RadiusSM` `6px`, transparent fill, hover `ShellChrome().Hover`, pressed `Selected`), separated from the switch by a `1×14px` vertical divider. Idle state omits verbose descriptions (showing only a compact `HH:MM` timestamp with full details on hover) and surfaces a red error pill with a detail popover only on warning or error.
- **Checklist rows (plugin checklists)**: Selection is conveyed solely by the accent checkbox; the row itself keeps a transparent fill with `1px solid border` and uses `hover` only on hover/press—**never fill the entire selected row with `selected` gray**.

---

## 4. Scheme A Two-Tone Semantic Icons (Duo Icons)

Global menus, sidebars, and settings group icons use **Scheme A two-tone semantic line icons** (`IconChrome` / `IconRow` `16px`, `IconAction` / `IconInline` `14px`, `IconMicro` `12px`):
- **Primary stroke**: Authored on a `24px` grid at `1.5px` round-cap stroke (`1.0px` detail) inheriting `currentColor`; `internal/icons` optically compensates stroke widths at `12px–16px` so rendered primary strokes stay crisp at ~`1.28px–1.33px` (`14px–16px`).
- **Semantic fill**: `#c9d8f3` (dark `#31456a`), marking document surfaces, panel surfaces, or core geometry.
- **Accent detail stroke**: `#547dd0` (dark `#779de8`), highlighting arrows, plus marks, carets, or active focus cues.

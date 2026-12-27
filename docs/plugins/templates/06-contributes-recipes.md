<!-- ai-guide:skip-start -->
# Template 06 · Mount-Point Recipes (One Minimal Runnable Plugin per `contributes` Kind)

> [← Template 05: Language & Theme](05-language-and-theme.md) · [Plugin Docs README](../README.md) · [Manifest & UI Schema](../reference/manifest-and-ui-schema.md)

---
<!-- ai-guide:skip-end -->

Match what the user asks for below, then copy that section as a minimal runnable plugin. All 24 `manifest.contributes` keys are covered one-to-one. Exempt permissions (`ui:*`, `storage`, `system:notify`, `system:badge`) are omitted for zero-warning validation. Read-only `file_viewers`, `languages` and standalone code renderers may omit `main.js`.

| What Users Say | Mount Point | Host API to Push Data / Control | Required Permissions |
| --- | --- | --- | --- |
| Shortcut / Command Palette | `commands` | `plugin.command` | Exempt (+ action) |
| Top-right button & badge | `titlebar_buttons` | `host.titlebar.set_button` | Exempt (`ui:titlebar`) |
| Page top-right ⋯ menu | `page_menu` | `plugin.command` (`note`) | Reading notes requires `notes:read` |
| Right-click selected text | `editor_menu` | `editor.selection`/`insert` | `editor:read`, `editor:write` |
| Place a template before built-in slash commands | `slash_menu` | `plugin.command`, `host.editor.insert` | Inserting text requires `editor:write` |
| Right-click note/folder | `sidebar_menu` | `plugin.command` (`note`/`folder`) | Copy requires `system:clipboard_write` |
| Right-click tab (incl. external) | `tab_menu` | `plugin.command` (`file`) | `notes:path`, `system:clipboard_write` |
| OS menu bar icon & drop | `menubar_items` | `host.menubar.set` | Clipboard example requires `system:clipboard_read`, `system:clipboard_write` |
| Slide open right-side panel | `panels` | `ui.open_panel`/`toggle_panel` | Exempt (`ui:panels`) |
| Collapsible card under tree | `sidebar_sections` | `host.ui.refresh` (`sidebar_section:`) | Example requires `notes:read`, `events:workspace` |
| Centered form/confirm modal | `dialogs` | `ui.open_dialog`/`close_dialog` | Exempt (`ui:notify`) |
| Card inside built-in Settings tab | `settings_sections` | `storage.get`/`set` | Exempt (`ui:settings`) |
| Live word count in bottom bar | `status_items` | `host.status.set` | Example requires `notes:read`, `events:workspace`, `events:note_saved` |
| Trailing badge on tree notes | `file_badges` | `sidebar.set_badges` | Example requires `notes:read`, `events:note_saved` |
| Custom icon pack & picker | `file_icons` | `sidebar.set_file_icons` | Exempt (`ui:sidebar`) |
| Hide folder names in tree/search | `ignored_dirs` | `sidebar.set_ignored_dirs` | Exempt (`ui:sidebar`) |
| Open custom format in tab | `file_viewers` | `blockView` (`readText`/`getFileUrl`) | Zero perms & no `main.js` |
| Full-window custom HTML stage | `stages` | `stage.open`/`emit`/`close` | Exempt (`ui:commands`) |
| Syntax highlighting for files/blocks | `languages` | No host API (declarative) | `permissions: []`, no `main.js` |
| Custom light/dark app skin | `themes` | `ui.set_theme_skin`/`theme_skin_state` | Exempt (`ui:appearance`) |
| Dot/grid paper behind editor | `backdrops` | `ui.set_backdrop`/`backdrop` | Exempt (`ui:appearance`) |
| Editable checklists and forms | `block_types` | Native blocks and slash menu | None |
| Code blocks and comment-tagged callouts | `block_decorators` | Renderer or comment signature | Insertion requires `editor:write` |
| Inbound `blockmd://plugin/<id>/<action>` link | `uri_handlers` | `plugin.uri` | Sensitive permission `events:uri` |

<!-- recipe:start commands -->
## `commands` · Commands & Shortcuts
**Users say**: "Insert today's date with a shortcut" or "Add a Command Palette command."
**Key points**: Cap: 64. A `command` binding dispatches `plugin.command`. Titlebar buttons may also target a `panel` directly. Visible commands appear in **Settings -> Shortcuts**; `hidden: true` forbids `shortcut`; avoid reserved keys.

File: `manifest.json`
```json
{
"app":"blockmd","schema_version":1,"id":"recipe-commands","category":"edit","version":"1.0.0","author":"Block",
"name":{"zh":"插入日期","en":"Insert Date"},"summary":{"zh":"按快捷键插入今天日期。","en":"Insert today's date via shortcut."},
"entry":{"js":"main.js"},"permissions":["editor:write"],
"contributes":{"commands":[{"id":"ins_date","title":{"zh":"插入日期","en":"Insert Date"},"shortcut":"cmd-alt-d"}]},
"icon":{"view_box":"0 0 24 24","stroke_paths":["M6 3h9l4 4v14H6z"]}
}
```

File: `main.js`
```js
import{serve,callHost}from"/runtime/block-sdk.js";
let en=0;const tr=(z,e)=>en?e:z;
serve((m,p)=>{
if(m==="plugin.initialize"){en=/^en/i.test(p?.locale||"");return{ready:true};}
if(m==="plugin.command"&&p?.command_id==="ins_date"){
const d=new Date().toISOString().slice(0,10);
callHost("host.editor.insert",{text:d,mode:"insert"});
return{ok:true,tone:"success",status:tr("已插入 "+d,"Inserted "+d)};
}
return{ok:true};
});
```
Full scenario: [Template 02](02-note-editor-ai.md).
<!-- recipe:end commands -->

<!-- recipe:start titlebar_buttons -->
## `titlebar_buttons` · Titlebar Buttons
**Users say**: "Add a top-right titlebar button to toggle a panel with a live badge."
**Key points**: Set exclusively `command` or `panel` (cap: 3); `host.titlebar.set_button` updates `badge` (<= 3 chars) & `active`. Optional `menu` (<= 8) opens on right-click while pinned; `ui:titlebar`/`ui:panels`/`storage` are exempt. To get the current file's **absolute path** in the button command, declare `notes:path` (read `context.file`); otherwise only the relative `context.note` is available. Copying to the clipboard also needs `system:clipboard_write`.

File: `manifest.json`
```json
{
"app":"blockmd","schema_version":1,"id":"recipe-titlebar-buttons","category":"tools","version":"1.0.0","author":"Block",
"name":{"zh":"顶栏计数","en":"Titlebar Counter"},"summary":{"zh":"顶栏按钮开关面板并显角标。","en":"Titlebar button toggles panel with badge."},
"entry":{"js":"main.js"},
"contributes":{"titlebar_buttons":[{"id":"btn","panel":"board","tooltip":{"zh":"计数","en":"Counter"},"icon":{"view_box":"0 0 24 24","stroke_paths":["M12 4l7 15H5z"]}}],"panels":[{"id":"board","title":{"zh":"计数","en":"Counter"},"icon":{"view_box":"0 0 24 24","stroke_paths":["M12 4l7 15H5z"]}}]},
"icon":{"view_box":"0 0 24 24","stroke_paths":["M12 4l7 15H5z"]}
}
```

File: `main.js`
```js
import{serve,callHost}from"/runtime/block-sdk.js";
let en=0,n=0;;const tr=(z,e)=>en?e:z;
const sync=()=>callHost("host.titlebar.set_button",{id:"btn",badge:n?String(n):"",active:n>0});
const page=()=>({title:tr("计数","Counter"),cards:[{id:"c",items:[
{kind:"metrics",metrics:[{label:tr("次数","Count"),value:String(n),tone:"notes"}]},
{kind:"actions",buttons:[{id:"inc",label:"+1",variant:"primary"},{id:"rst",label:tr("清零","Reset"),variant:"secondary"}]},
]}]});
serve((m,p)=>{
if(m==="plugin.initialize"){en=/^en/i.test(p?.locale||"");n=Number(callHost("host.storage.get",{key:"n"})?.value||0);sync();return{ready:true};}
if(m==="plugin.render"&&p?.surface==="panel:board")return{page:page()};
if(m==="plugin.action"&&p?.surface==="panel:board"){
n=p.action_id==="rst"?0:n+1;callHost("host.storage.set",{key:"n",value:n});sync();
return{ok:true,status:String(n),page:page()};
}
return{ok:true};
});
```
<!-- recipe:end titlebar_buttons -->

<!-- recipe:start page_menu -->
## `page_menu` · Page ⋯ Menu
**Users say**: "Add a Word Count action to the note's top-right ⋯ menu."
**Key points**: Appears in top-right `⋯` menu on all pages (cap: 16); auto-deduped with visible `titlebar_buttons`. Reads `context.note`; calling `host.notes.read` requires `notes:read`.

File: `manifest.json`
```json
{
"app":"blockmd","schema_version":1,"id":"recipe-page-menu","category":"tools","version":"1.0.0","author":"Block",
"name":{"zh":"页面字数","en":"Page Word Count"},"summary":{"zh":"页面菜单统计当前笔记字数。","en":"Count note chars from page menu."},
"entry":{"js":"main.js"},"permissions":["notes:read"],
"contributes":{"commands":[{"id":"wc","title":{"zh":"统计字数","en":"Word Count"}}],"page_menu":[{"id":"wc","title":{"zh":"统计字数","en":"Word Count"},"command":"wc"}]},
"icon":{"view_box":"0 0 24 24","stroke_paths":["M6 3h9l4 4v14H6z"]}
}
```

File: `main.js`
```js
import{serve,callHost}from"/runtime/block-sdk.js";
let en=0;const tr=(z,e)=>en?e:z;
serve((m,p)=>{
if(m==="plugin.initialize"){en=/^en/i.test(p?.locale||"");return{ready:true};}
if(m==="plugin.command"&&p?.command_id==="wc"){
const path=p?.context?.note||callHost("host.notes.active",{})?.path||"";
if(!path)return{ok:true,tone:"warning",status:tr("无笔记","No note")};
const c=(callHost("host.notes.read",{path})?.content||"").replace(/\s+/g,"").length;
return{ok:true,tone:"info",status:tr(c+" 字",c+" chars")};
}
return{ok:true};
});
```
<!-- recipe:end page_menu -->

<!-- recipe:start editor_menu -->
## `editor_menu` · Editor Context Menu
**Users say**: "Right-click selected text in the editor to highlight it."
Add up to 16 entries to the context menus of Markdown, source and grid editors. Reading the selection requires `editor:read` and inserting requires `editor:write`. This example only highlights Markdown.

File: `manifest.json`
```json
{
"app":"blockmd","schema_version":1,"id":"recipe-editor-menu","category":"edit","version":"1.0.0","author":"Block",
"name":{"zh":"选区高亮","en":"Highlight Selection"},"summary":{"zh":"编辑器右键高亮选中文字。","en":"Highlight selected text from editor menu."},
"entry":{"js":"main.js"},"permissions":["editor:read","editor:write"],
"contributes":{"commands":[{"id":"wrap","title":{"zh":"高亮选区","en":"Highlight"},"hidden":true}],"editor_menu":[{"id":"hl","title":{"zh":"高亮选区","en":"Highlight"},"command":"wrap"}]},
"icon":{"view_box":"0 0 24 24","stroke_paths":["M6 3h9l4 4v14H6z"]}
}
```

File: `main.js`
```js
import{serve,callHost}from"/runtime/block-sdk.js";
let en=0;const tr=(z,e)=>en?e:z;
serve((m,p)=>{
if(m==="plugin.initialize"){en=/^en/i.test(p?.locale||"");return{ready:true};}
if(m==="plugin.command"&&p?.command_id==="wrap"){
const sel=callHost("host.editor.selection",{});
if(sel.kind!=="markdown")return{ok:true,tone:"warning",status:tr("请在笔记正文使用","Select text in a note")};
const s=sel.text||"";
if(!s.trim())return{ok:true,tone:"warning",status:tr("请先选字","Select text")};
callHost("host.editor.insert",{text:"=="+s+"==",mode:"replace",expected_selection:sel.selection_token});
return{ok:true,tone:"success",status:tr("已高亮","Highlighted")};
}
return{ok:true};
});
```
<!-- recipe:end editor_menu -->

<!-- recipe:start slash_menu -->
## `slash_menu` Slash menu

Type `/` in an empty Markdown paragraph to see this action above the built-ins. You can also type `、mtg` and press Enter or click Meeting Task to insert a task. Omit `order` to place it after built-ins. The command's `hidden: true` hides it from the palette and shortcut settings only.

File: `manifest.json`
```json
{
  "app":"blockmd","schema_version":1,"id":"recipe-slash-menu","category":"edit","version":"1.0.0","author":"Block",
  "name":{"zh":"会议待办","en":"Meeting Task"},
  "summary":{"zh":"在斜杠菜单中插入会议待办。","en":"Insert a meeting task from the slash menu."},
  "entry":{"js":"main.js"},"permissions":["editor:write"],
  "permission_reasons":{"editor:write":{"zh":"在光标处插入待办。","en":"Insert a task at the cursor."}},
  "contributes":{
    "commands":[{"id":"insert","title":{"zh":"插入会议待办","en":"Insert Meeting Task"},"hidden":true}],
    "slash_menu":[{"id":"meeting","title":{"zh":"会议待办","en":"Meeting Task"},"command":"insert","order":-100,"keywords":["mtg","huiyi","会议","meeting"]}]
  },
  "icon":{"view_box":"0 0 24 24","stroke_paths":["M4 4H20V20H4Z","M8 12L11 15L16 9"]}
}
```

File: `main.js`
```js
import { serve, callHost } from "/runtime/block-sdk.js";
let en = false;
serve((method, params) => {
  if (method === "plugin.initialize") {
    en = /^en/i.test(params.locale || "");
    return { ready: true };
  }
  if (method === "plugin.command" && params.command_id === "insert" && params.context.source === "slash_menu") {
    callHost("host.editor.insert", { text: en ? "- [ ] Send meeting notes" : "- [ ] 发送会议纪要" });
  }
  return { ok: true };
});
```
<!-- recipe:end slash_menu -->

<!-- recipe:start sidebar_menu -->
## `sidebar_menu` · Sidebar Context Menu
**Users say**: "Right-click a note or folder in the file tree to copy its relative path."
**Key points**: Active notebook file tree only (cap: 16); `targets` (`note`/`folder`, default `["note"]`) is valid only here. Notes pass `context.note`, folders pass `context.folder`; `copy_text` needs `system:clipboard_write`.

File: `manifest.json`
```json
{
"app":"blockmd","schema_version":1,"id":"recipe-sidebar-menu","category":"organize","version":"1.0.0","author":"Block",
"name":{"zh":"复制相对路径","en":"Copy Relative Path"},"summary":{"zh":"右键文件树复制相对路径。","en":"Copy relative path from sidebar menu."},
"entry":{"js":"main.js"},"permissions":["system:clipboard_write"],
"contributes":{"commands":[{"id":"cp","title":{"zh":"复制相对路径","en":"Copy Path"},"hidden":true}],"sidebar_menu":[{"id":"cp","title":{"zh":"复制相对路径","en":"Copy Path"},"command":"cp","targets":["note","folder"]}]},
"icon":{"view_box":"0 0 24 24","stroke_paths":["M6 3h9l4 4v14H6z"]}
}
```

File: `main.js`
```js
import{serve}from"/runtime/block-sdk.js";
let en=0;const tr=(z,e)=>en?e:z;
serve((m,p)=>{
if(m==="plugin.initialize"){en=/^en/i.test(p?.locale||"");return{ready:true};}
if(m==="plugin.command"&&p?.command_id==="cp"){
const r=p?.context?.note||p?.context?.folder||"";
return r?{ok:true,tone:"success",copy_text:r,status:tr("已复制","Copied")}:{ok:true,tone:"warning",status:tr("无目标","No target")};
}
return{ok:true};
});
```
Full scenario: [Template 03](03-file-tree-and-open.md).
<!-- recipe:end sidebar_menu -->

<!-- recipe:start tab_menu -->
## `tab_menu` · Tab Context Menu
**Users say**: "Right-click any open tab to copy its full on-disk path."
**Key points**: Mounts in the tab bar context menu (cap: 16), including files opened outside notebooks. `notes:path` fills `context.file` with absolute path; `copy_text` needs `system:clipboard_write`.

File: `manifest.json`
```json
{
"app":"blockmd","schema_version":1,"id":"recipe-tab-menu","category":"tools","version":"1.0.0","author":"Block",
"name":{"zh":"复制标签路径","en":"Copy Tab Path"},"summary":{"zh":"右键标签页复制文件完整路径。","en":"Copy full file path from tab menu."},
"entry":{"js":"main.js"},"permissions":["notes:path","system:clipboard_write"],
"contributes":{"commands":[{"id":"cp","title":{"zh":"复制完整路径","en":"Copy Full Path"},"hidden":true}],"tab_menu":[{"id":"cp","title":{"zh":"复制完整路径","en":"Copy Full Path"},"command":"cp"}]},
"icon":{"view_box":"0 0 24 24","stroke_paths":["M6 3h9l4 4v14H6z"]}
}
```

File: `main.js`
```js
import{serve}from"/runtime/block-sdk.js";
let en=0;const tr=(z,e)=>en?e:z;
serve((m,p)=>{
if(m==="plugin.initialize"){en=/^en/i.test(p?.locale||"");return{ready:true};}
if(m==="plugin.command"&&p?.command_id==="cp"){
const f=p?.context?.file||p?.context?.note||"";
return f?{ok:true,tone:"success",copy_text:f,status:tr("已复制","Copied")}:{ok:true,tone:"warning",status:tr("无路径","No path")};
}
return{ok:true};
});
```
<!-- recipe:end tab_menu -->

<!-- recipe:start menubar_items -->
## `menubar_items` · System Menu Bar Items
**Users say**: "Put a macOS menu bar icon to capture clipboard or dropped text."
**Key points**: **Icon gotcha**: draws `stroke_paths`/`accent_paths` only; cap: 2; `command` xor `menu`; `drop` is macOS-only. `input: "clipboard"` requires `system:clipboard_read`; `host.menubar.set` pushes <= 20 dynamic items (`context.payload`).

File: `manifest.json`
```json
{
"app":"blockmd","schema_version":1,"id":"recipe-menubar-items","category":"tools","version":"1.0.0","author":"Block",
"name":{"zh":"菜单栏剪贴簿","en":"Menubar Clipbox"},"summary":{"zh":"菜单栏保存剪贴板或拖入文字。","en":"Save clipboard/dropped text in menu bar."},
"entry":{"js":"main.js"},"permissions":["system:clipboard_read","system:clipboard_write"],
"contributes":{"commands":[{"id":"sv","title":{"zh":"存剪贴板","en":"Save"},"hidden":true},{"id":"cp","title":{"zh":"复制","en":"Copy"},"hidden":true}],"menubar_items":[{"id":"box","icon":{"view_box":"0 0 24 24","stroke_paths":["M4 6h16v12H4z"],"accent_paths":["M8 12h8"]},"tooltip":{"zh":"剪贴簿","en":"Clipbox"},"menu":[{"id":"g","title":{"zh":"存剪贴板","en":"Save Clip"},"command":"sv","input":"clipboard"}],"drop":{"command":"sv","accept":["text"]}}]},
"icon":{"view_box":"0 0 24 24","stroke_paths":["M4 6h16v12H4z"],"accent_paths":["M8 12h8"]}
}
```

File: `main.js`
```js
import{serve,callHost}from"/runtime/block-sdk.js";
let en=0,list=[];;const tr=(z,e)=>en?e:z;
const sync=()=>callHost("host.menubar.set",{id:"box",title:list.length?String(list.length):"",menu:list.slice(0,5).map((t,i)=>({id:"i"+i,title:t.slice(0,24),command:"cp",payload:t}))});
serve((m,p)=>{
if(m==="plugin.initialize"){en=/^en/i.test(p?.locale||"");list=callHost("host.storage.get",{key:"l"})?.value||[];sync();return{ready:true};}
if(m==="plugin.command"){
const c=p?.context||{};
if(p.command_id==="sv"){
const t=String(c.text||"").trim();
if(!t)return{ok:true,tone:"warning",status:tr("无文字","No text")};
list=[t,...list.filter((x)=>x!==t)].slice(0,5);callHost("host.storage.set",{key:"l",value:list});sync();
return{ok:true,tone:"success",status:tr("已存","Saved")};
}
if(p.command_id==="cp"&&c.payload)return{ok:true,tone:"success",copy_text:c.payload,status:tr("已复制","Copied")};
}
return{ok:true};
});
```
<!-- recipe:end menubar_items -->

<!-- recipe:start panels -->
## `panels` · Right-Side Panels
**Users say**: "Slide open a right-side scratchpad panel while writing."
**Key points**: Surface `panel:<id>` (cap: 8); open via `host.ui.toggle_panel` or `titlebar_buttons.panel`. Call `host.ui.refresh({ surface: "panel:pad" })` to update; `ui:panels`/`storage` are exempt.

File: `manifest.json`
```json
{
"app":"blockmd","schema_version":1,"id":"recipe-panels","category":"tools","version":"1.0.0","author":"Block",
"name":{"zh":"草稿面板","en":"Scratchpad Panel"},"summary":{"zh":"右侧自动保存草稿面板。","en":"Right-side autosaving scratchpad."},
"entry":{"js":"main.js"},
"contributes":{"commands":[{"id":"tog","title":{"zh":"开关草稿","en":"Toggle Pad"}}],"panels":[{"id":"pad","title":{"zh":"草稿","en":"Scratchpad"},"icon":{"view_box":"0 0 24 24","stroke_paths":["M4 5h16v14H4z","M9 5v14"]}}]},
"icon":{"view_box":"0 0 24 24","stroke_paths":["M4 5h16v14H4z","M9 5v14"]}
}
```

File: `main.js`
```js
import{serve,callHost}from"/runtime/block-sdk.js";
let en=0,memo="";;const tr=(z,e)=>en?e:z;
const page=(v)=>({title:tr("草稿","Scratchpad"),cards:[{id:"p",items:[
{kind:"input",id:"m",label:tr("想法","Idea"),value:typeof v==="string"?v:memo,layout:"stacked",autosave:"sv"},
{kind:"actions",buttons:[{id:"clr",label:tr("清空","Clear"),variant:"secondary"}]},
]}]});
serve((m,p)=>{
if(m==="plugin.initialize"){en=/^en/i.test(p?.locale||"");memo=String(callHost("host.storage.get",{key:"m"})?.value||"");return{ready:true};}
if(m==="plugin.command"&&p?.command_id==="tog"){const r=callHost("host.ui.toggle_panel",{id:"pad"});return{ok:true,status:r?.open?tr("已开","Open"):tr("已关","Closed")};}
if(m==="plugin.render"&&p?.surface==="panel:pad")return{page:page(p?.values?.m)};
if(m==="plugin.action"&&p?.surface==="panel:pad"){
memo=p.action_id==="clr"?"":String(p?.values?.m||"");callHost("host.storage.set",{key:"m",value:memo});
return{ok:true,status:tr("已存","Saved"),page:page(memo),values:{m:memo}};
}
return{ok:true};
});
```
<!-- recipe:end panels -->

<!-- recipe:start sidebar_sections -->
## `sidebar_sections` · Left Sidebar Sections
**Users say**: "Show a collapsible recent-notes card under the left file tree."
**Key points**: Surface `sidebar_section:<id>` (cap: 4) with `collapsible`/`default_collapsed`; prefer `log_list`/`kv`. Refresh on `note.opened` (`events:workspace`); wrap `host.notes.open` in `try/catch` (`-32005` headless).

File: `manifest.json`
```json
{
"app":"blockmd","schema_version":1,"id":"recipe-sidebar-sections","category":"organize","version":"1.0.0","author":"Block",
"name":{"zh":"最近笔记","en":"Recent Notes"},"summary":{"zh":"左栏底部展示最近修改笔记。","en":"Recent notes card in left sidebar."},
"entry":{"js":"main.js"},"permissions":["notes:read","events:workspace"],
"contributes":{"sidebar_sections":[{"id":"rec","title":{"zh":"最近修改","en":"Recent"},"collapsible":true,"icon":{"view_box":"0 0 24 24","stroke_paths":["M6 3h9l4 4v14H6z"]}}]},
"icon":{"view_box":"0 0 24 24","stroke_paths":["M6 3h9l4 4v14H6z"]}
}
```

File: `main.js`
```js
import{serve,callHost}from"/runtime/block-sdk.js";
let en=0,paths=[];;const tr=(z,e)=>en?e:z;
function page(){
let ns=[];
try{ns=callHost("host.notes.list",{})?.notes||[];}catch{}
paths=ns.sort((a,b)=>String(b.mod_time||"").localeCompare(String(a.mod_time||""))).slice(0,5).map((n)=>n.path);
return{title:tr("最近","Recent"),cards:[{id:"l",items:[{kind:"log_list",empty_text:tr("无笔记","No notes"),entries:paths.map((x,i)=>({title:x.split("/").pop()||x,action_id:"o"+i}))}]}]};
}
serve((m,p)=>{
if(m==="plugin.initialize"){en=/^en/i.test(p?.locale||"");return{ready:true};}
if(m==="plugin.render"&&p?.surface==="sidebar_section:rec")return{page:page()};
if(m==="plugin.action"&&p?.surface==="sidebar_section:rec"){
const t=paths[Number(String(p?.action_id||"").slice(1))];
if(t){try{callHost("host.notes.open",{path:t});}catch{}}
return{ok:true,status:t||tr("无","None")};
}
if(m==="plugin.event"){
if(p?.event==="locale.changed"&&p?.locale)en=/^en/i.test(p.locale);
if(p?.event==="note.opened")callHost("host.ui.refresh",{surface:"sidebar_section:rec"});
return{handled:true};
}
return{ok:true};
});
```
<!-- recipe:end sidebar_sections -->

<!-- recipe:start dialogs -->
## `dialogs` · Modal Dialogs
**Users say**: "Pop up a centered modal form to save a memo" or "Confirm before deleting."
**Key points**: Surface `dialog:<id>` (cap: 16); `width` `320`–`720` (default `460`). Open via `host.ui.open_dialog({ id })` (returns `dialog_token`); close via `host.ui.close_dialog({ id })`.

File: `manifest.json`
```json
{
"app":"blockmd","schema_version":1,"id":"recipe-dialogs","category":"tools","version":"1.0.0","author":"Block",
"name":{"zh":"备忘弹窗","en":"Memo Dialog"},"summary":{"zh":"弹出居中对话框记录备忘。","en":"Modal dialog to save a quick memo."},
"entry":{"js":"main.js"},
"contributes":{"commands":[{"id":"open","title":{"zh":"打开备忘弹窗","en":"Open Memo"}}],"dialogs":[{"id":"memo","title":{"zh":"备忘","en":"Memo"},"width":440,"icon":{"view_box":"0 0 24 24","stroke_paths":["M6 3h9l4 4v14H6z"]}}]},
"icon":{"view_box":"0 0 24 24","stroke_paths":["M6 3h9l4 4v14H6z"]}
}
```

File: `main.js`
```js
import{serve,callHost}from"/runtime/block-sdk.js";
let en=0;const tr=(z,e)=>en?e:z;
const page=(v)=>({title:tr("备忘","Memo"),cards:[{id:"f",items:[
{kind:"input",id:"t",label:tr("内容","Text"),value:v||"",layout:"stacked"},
{kind:"actions",buttons:[{id:"ok",label:tr("保存","Save"),variant:"primary"},{id:"no",label:tr("取消","Cancel"),variant:"secondary"}]},
]}]});
serve((m,p)=>{
if(m==="plugin.initialize"){en=/^en/i.test(p?.locale||"");return{ready:true};}
if(m==="plugin.command"&&p?.command_id==="open"){callHost("host.ui.open_dialog",{id:"memo"});return{ok:true};}
if(m==="plugin.render"&&p?.surface==="dialog:memo")return{page:page(p?.values?.t??String(callHost("host.storage.get",{key:"m"})?.value||""))};
if(m==="plugin.action"&&p?.surface==="dialog:memo"){
if(p.action_id==="ok")callHost("host.storage.set",{key:"m",value:String(p?.values?.t||"")});
callHost("host.ui.close_dialog",{id:"memo"});
return{ok:true,status:p.action_id==="ok"?tr("已存","Saved"):tr("取消","Canceled")};
}
return{ok:true};
});
```
<!-- recipe:end dialogs -->

<!-- recipe:start settings_sections -->
## `settings_sections` · Settings Sections
**Users say**: "Append a small daily goal card to Settings -> Appearance."
**Key points**: Surface `settings_section:<id>` (cap: 8); `tab`: `ai`, `appearance`, `folders`, or `shortcuts`. Prefer `surfaces: ["settings_page"]` for full settings; `autosave` triggers `plugin.action`.

File: `manifest.json`
```json
{
"app":"blockmd","schema_version":1,"id":"recipe-settings-sections","category":"tools","version":"1.0.0","author":"Block",
"name":{"zh":"写作目标","en":"Writing Goal"},"summary":{"zh":"外观设置末尾嵌入写作目标卡。","en":"Embed writing goal in Settings -> Appearance."},
"entry":{"js":"main.js"},
"contributes":{"settings_sections":[{"id":"goal","tab":"appearance","title":{"zh":"写作目标","en":"Goal"},"icon":{"view_box":"0 0 24 24","stroke_paths":["M12 4l7 15H5z"]}}]},
"icon":{"view_box":"0 0 24 24","stroke_paths":["M12 4l7 15H5z"]}
}
```

File: `main.js`
```js
import{serve,callHost}from"/runtime/block-sdk.js";
let en=0,cfg={on:true,target:"500"};;const tr=(z,e)=>en?e:z;
const page=(v)=>{
const c={...cfg,...(v||{})};
return{title:tr("写作目标","Goal"),cards:[{id:"g",items:[
{kind:"switch",id:"on",label:tr("启用","Enable"),value:Boolean(c.on),autosave:"s"},
{kind:"input",id:"target",label:tr("字数","Words"),value:String(c.target||"500"),autosave:"s",visible_when:{control_id:"on",equals:true}},
]}]};
};
serve((m,p)=>{
if(m==="plugin.initialize"){en=/^en/i.test(p?.locale||"");cfg={...cfg,...(callHost("host.storage.get",{key:"c"})?.value||{})};return{ready:true};}
if(m==="plugin.render"&&p?.surface==="settings_section:goal")return{page:page(p?.values)};
if(m==="plugin.action"&&p?.surface==="settings_section:goal"){
cfg={on:Boolean(p?.values?.on),target:String(p?.values?.target||"500")};callHost("host.storage.set",{key:"c",value:cfg});
return{ok:true,status:tr("已存","Saved"),page:page(cfg)};
}
return{ok:true};
});
```
Dedicated settings page: [Template 01](01-single-file-tool.md).
<!-- recipe:end settings_sections -->

<!-- recipe:start status_items -->
## `status_items` · Bottom Status Bar
**Users say**: "Show active note char count in the bottom status bar."
**Key points**: Cap: 4. `text`, `command`, and `icon` are all optional in manifest; push via `host.status.set`. `text <= 40` chars, no Emoji (`""` hides item); `tooltip <= 200`; resets on notebook switch.

File: `manifest.json`
```json
{
"app":"blockmd","schema_version":1,"id":"recipe-status-items","category":"tools","version":"1.0.0","author":"Block",
"name":{"zh":"状态栏字数","en":"Status Counter"},"summary":{"zh":"状态栏实时显示当前笔记字数。","en":"Live note char count in status bar."},
"entry":{"js":"main.js"},"permissions":["notes:read","events:workspace","events:note_saved"],
"contributes":{"commands":[{"id":"ref","title":{"zh":"刷新","en":"Refresh"},"hidden":true}],"status_items":[{"id":"wc","text":{"zh":"0 字","en":"0 chars"},"command":"ref","icon":{"view_box":"0 0 24 24","stroke_paths":["M6 3h9l4 4v14H6z"]}}]},
"icon":{"view_box":"0 0 24 24","stroke_paths":["M6 3h9l4 4v14H6z"]}
}
```

File: `main.js`
```js
import{serve,callHost}from"/runtime/block-sdk.js";
let en=0;const tr=(z,e)=>en?e:z;
function upd(p){
let path=p||"",txt="";
if(!path){try{path=callHost("host.notes.active",{})?.path||"";}catch{}}
if(path){try{txt=callHost("host.notes.read",{path})?.content||"";}catch{}}
const n=txt.replace(/\s+/g,"").length,label=path?tr(n+" 字",n+" chars"):tr("无笔记","No note");
callHost("host.status.set",{id:"wc",text:label,tooltip:path});
return label;
}
serve((m,p)=>{
if(m==="plugin.initialize"){en=/^en/i.test(p?.locale||"");upd();return{ready:true};}
if(m==="plugin.command"&&p?.command_id==="ref")return{ok:true,status:upd(p?.context?.note)};
if(m==="plugin.event"){
if(p?.event==="locale.changed"&&p?.locale)en=/^en/i.test(p.locale);
if(["note.opened","note.saved","locale.changed"].includes(p?.event))upd(p?.path);
return{handled:true};
}
return{ok:true};
});
```
<!-- recipe:end status_items -->

<!-- recipe:start file_badges -->
## `file_badges` · File Tree Badges
**Users say**: "Show unchecked task counts as trailing badges in the file tree."
**Key points**: Up to 4 badge styles (`id` + required `icon`), max 2 per row; `host.sidebar.set_badges` caps at 512. `text <= 4`, `tooltip <= 120`, no Emoji; keys are relative `/` paths; supports `patch`/`clear`.

File: `manifest.json`
```json
{
"app":"blockmd","schema_version":1,"id":"recipe-file-badges","category":"organize","version":"1.0.0","author":"Block",
"name":{"zh":"待办角标","en":"Todo Badges"},"summary":{"zh":"文件树行尾显示未完成待办数。","en":"Show open task counts in file tree."},
"entry":{"js":"main.js"},"permissions":["notes:read","events:note_saved"],
"contributes":{"file_badges":[{"id":"todo","tooltip":{"zh":"待办","en":"Tasks"},"icon":{"view_box":"0 0 24 24","stroke_paths":["M12 4l7 15H5z"]}}]},
"icon":{"view_box":"0 0 24 24","stroke_paths":["M12 4l7 15H5z"]}
}
```

File: `main.js`
```js
import{serve,callHost}from"/runtime/block-sdk.js";
let en=0;const tr=(z,e)=>en?e:z;
function scan(){
let ns=[];
try{ns=callHost("host.notes.list",{})?.notes||[];}catch{return;}
const entries={};
for(const n of ns.slice(0,200)){
try{
const c=((callHost("host.notes.read",{path:n.path})?.content||"").match(/^\s*[-*]\s+\[ \]/gm)||[]).length;
if(c>0)entries[n.path]={text:c>99?"99+":String(c),tooltip:tr(c+" 待办",c+" tasks"),tone:"warning"};
}catch{}
}
callHost("host.sidebar.set_badges",{badge_id:"todo",entries});
}
serve((m,p)=>{
if(m==="plugin.initialize"){en=/^en/i.test(p?.locale||"");scan();return{ready:true};}
if(m==="plugin.event"&&(p?.event==="note.saved"||p?.event==="note.deleted")){scan();return{handled:true};}
return{ok:true};
});
```
<!-- recipe:end file_badges -->

<!-- recipe:start file_icons -->
## `file_icons` · File Icon Packs
**Users say**: "Add a Notion-style custom icon pack with sidebar click-to-pick."
**Key points**: Cap: 1 pack; `pack` JSON is strictly decoded (<= 512 KiB, 1–16 categories, 1–256 icons); `ref` xor `spec`. **Defaults gotcha**: only `context_menu` defaults to `true`; set `picker: true` and `sync_tabs: true` explicitly.

File: `manifest.json`
```json
{
"app":"blockmd","schema_version":1,"id":"recipe-file-icons","category":"appearance","version":"1.0.0","author":"Block",
"name":{"zh":"极简图标包","en":"Mini Icon Pack"},"summary":{"zh":"提供文件与文件夹图标选择器。","en":"Sidebar file icon pack with picker."},
"entry":{"js":"main.js"},"surfaces":["settings_page"],
"contributes":{"file_icons":[{"id":"mini","title":{"zh":"极简图标","en":"Mini Icons"},"pack":"icons.json","picker":true,"sync_tabs":true,"context_menu":true}]},
"icon":{"view_box":"0 0 24 24","stroke_paths":["M12 4l7 15H5z"]}
}
```

File: `icons.json`
```json
{"schema_version":1,"categories":[{"id":"base","name":{"zh":"常用","en":"General"},"icon":"doc"}],"icons":[{"id":"doc","category":"base","name":{"zh":"文档","en":"Doc"},"keywords":["doc"],"ref":"note"},{"id":"star","category":"base","name":{"zh":"星标","en":"Star"},"keywords":["star"],"spec":{"view_box":"0 0 24 24","stroke_paths":["M12 4l7 15H5z"]}}]}
```

File: `main.js`
```js
import{serve,callHost}from"/runtime/block-sdk.js";
let en=0,syncTabs=true;;const tr=(z,e)=>en?e:z;
const page=(on)=>({title:tr("极简图标","Mini Icons"),cards:[{id:"p",items:[
{kind:"switch",id:"s",label:tr("同步标签页","Sync tabs"),value:Boolean(on),autosave:"sv"},
{kind:"actions",buttons:[{id:"clr",label:tr("清空图标","Clear Icons"),variant:"danger"}]},
]}]});
serve((m,p)=>{
if(m==="plugin.initialize"){en=/^en/i.test(p?.locale||"");syncTabs=Boolean(callHost("host.sidebar.get_file_icons",{})?.prefs?.sync_tabs??true);return{ready:true};}
if(m==="plugin.render"&&p?.surface==="settings_page")return{page:page(p?.values?.s??syncTabs)};
if(m==="plugin.action"&&p?.surface==="settings_page"){
if(p.action_id==="clr"){callHost("host.sidebar.set_file_icons",{clear:true});return{ok:true,status:tr("已清空","Cleared"),page:page(syncTabs)};}
syncTabs=Boolean(p?.values?.s);callHost("host.sidebar.set_file_icons",{prefs:{picker:true,sync_tabs:syncTabs,context_menu:true}});
return{ok:true,status:tr("已存","Saved"),page:page(syncTabs)};
}
return{ok:true};
});
```
<!-- recipe:end file_icons -->

<!-- recipe:start ignored_dirs -->
## `ignored_dirs` · Ignored Directories
**Users say**: "Hide node_modules, .cache, and dist, plus extra runtime names."
**Key points**: Up to 32 **bare folder names** (1–128B, no `/`/`\`/`.`/`..`); still requires `entry` (`main.js`). `host.sidebar.set_ignored_dirs({ dirs })` sets runtime names (max 32, in-memory, cleared on restart).

File: `manifest.json`
```json
{
"app":"blockmd","schema_version":1,"id":"recipe-ignored-dirs","category":"organize","version":"1.0.0","author":"Block",
"name":{"zh":"隐藏目录","en":"Hide Folders"},"summary":{"zh":"隐藏构建目录并支持追加目录名。","en":"Hide build folders plus runtime names."},
"entry":{"js":"main.js"},"surfaces":["settings_page"],
"contributes":{"ignored_dirs":["node_modules",".cache","dist"]},
"icon":{"view_box":"0 0 24 24","stroke_paths":["M4 5h16v14H4z","M9 5v14"]}
}
```

File: `main.js`
```js
import{serve,callHost}from"/runtime/block-sdk.js";
let en=0,extra="";;const tr=(z,e)=>en?e:z;
const apply=(s)=>{
const dirs=String(s||"").split(",").map((x)=>x.trim()).filter((x)=>x&&!/[\/\\]/.test(x)&&x!=="."&&x!=="..").slice(0,32);
callHost("host.sidebar.set_ignored_dirs",{dirs});return dirs.length;
};
const page=(v)=>({title:tr("隐藏目录","Hide Folders"),cards:[{id:"d",items:[
{kind:"input",id:"x",label:tr("额外隐藏（逗号）","Extra dirs (comma)"),value:typeof v==="string"?v:extra,layout:"stacked"},
{kind:"actions",buttons:[{id:"ok",label:tr("应用","Apply"),variant:"primary"}]},
]}]});
serve((m,p)=>{
if(m==="plugin.initialize"){en=/^en/i.test(p?.locale||"");extra=String(callHost("host.storage.get",{key:"x"})?.value||"");if(extra)apply(extra);return{ready:true};}
if(m==="plugin.render"&&p?.surface==="settings_page")return{page:page(p?.values?.x)};
if(m==="plugin.action"&&p?.surface==="settings_page"){
extra=String(p?.values?.x||"");callHost("host.storage.set",{key:"x",value:extra});
return{ok:true,status:String(apply(extra)),page:page(extra)};
}
return{ok:true};
});
```
<!-- recipe:end ignored_dirs -->

<!-- recipe:start file_viewers -->
## `file_viewers` · Custom File Viewers
**Users say**: "Preview .csv files as a clean table directly in a Block tab."
**Key points**: **Zero `main.js` (read-only)**: omit `entry` with `permissions: []` for a pure offline `web/` WebView. Cap: 16 (1–32 exts); respects file visibility and supports OS "Open With"; `await` all `blockView.*` (use `getFileUrl()` for large files).

File: `manifest.json`
```json
{
"app":"blockmd","schema_version":1,"id":"recipe-file-viewers","category":"tools","version":"1.0.0","author":"Block",
"name":{"zh":"CSV 查看器","en":"CSV Viewer"},"summary":{"zh":"零进程只读 CSV 表格查看器。","en":"Zero-JS read-only .csv table viewer."},
"permissions":[],
"contributes":{"file_viewers":[{"id":"csv","title":{"zh":"CSV","en":"CSV"},"extensions":[".csv"],"entry":"web/viewer.html","icon":"table","editable":false}]},
"icon":{"view_box":"0 0 24 24","stroke_paths":["M6 3h9l4 4v14H6z"]}
}
```

File: `web/viewer.html`
```html
<!doctype html><html><meta charset="utf-8"><style>
body{margin:0;font:13px/1.5 sans-serif;background:var(--bg,#fff);color:var(--fg,#181a1f)}
header{display:flex;justify-content:space-between;padding:8px 12px;border-bottom:1px solid #ddd}
table{width:100%;border-collapse:collapse}th,td{padding:6px 8px;border-bottom:1px solid #ddd;text-align:left}
</style><header><b id="n">CSV</b><span><button id="rv">Reveal</button> <button id="op">Open</button></span></header><table id="t"></table><script>
const bv=window.blockView,th=(_,p)=>{if(p){const s=document.documentElement.style;if(p.bg)s.setProperty("--bg",p.bg);if(p.fg)s.setProperty("--fg",p.fg);}};
window.__blockSetTheme=th;
(async()=>{
  const i=await bv.getFileInfo(),en=/^en/i.test(i.locale||"");
  n.textContent=i.name||"CSV";rv.textContent=en?"Reveal":"定位";op.textContent=en?"Open":"外开";
  th(0,i.palette);bv.onThemeChange(p=>th(0,p));
  rv.onclick=()=>bv.revealInFolder();op.onclick=()=>bv.openWithDefaultApp();
  (await bv.readText()).trim().split(/\r?\n/).slice(0,200).forEach((l,r)=>{
    const tr=t.insertRow();l.split(",").forEach(c=>{const e=document.createElement(r?"td":"th");e.textContent=c.trim();tr.appendChild(e);});
  });
})();</script></html>
```
Large-file streaming: [Template 04](04-large-file-viewer.md).
<!-- recipe:end file_viewers -->

<!-- recipe:start stages -->
## `stages` · Full-Window WebView Stages
**Users say**: "Open a full-window HTML prompt-card stage with two-way RPC."
**Key points**: Globally single-active offline WebView (`entry` in `web/`; cap: 8; `Esc` closes); `full_window: true` injects titlebar/inset vars. `getInitState()` flattens `state` keys to top level; `invoke(act)` calls `plugin.stage_action`.

File: `manifest.json`
```json
{
"app":"blockmd","schema_version":1,"id":"recipe-stages","category":"tools","version":"1.0.0","author":"Block",
"name":{"zh":"灵感舞台","en":"Prompt Stage"},"summary":{"zh":"全屏离线交互舞台抽写作灵感。","en":"Full-window offline prompt stage."},
"entry":{"js":"main.js"},
"contributes":{"commands":[{"id":"open","title":{"zh":"打开舞台","en":"Open Stage"}}],"stages":[{"id":"deck","title":{"zh":"灵感舞台","en":"Prompt Stage"},"entry":"web/index.html","full_window":true}]},
"icon":{"view_box":"0 0 24 24","stroke_paths":["M12 4l7 15H5z"]}
}
```

File: `main.js`
```js
import{serve,callHost}from"/runtime/block-sdk.js";
let en=0,i=0;
const T=[["三句话总结今天收获。","Summarize today in 3 sentences."],["把难题讲给小学生听。","Explain your hard topic simply."]];
const pick=()=>T[i % T.length][en?1:0];
serve((m,p)=>{
if(m==="plugin.initialize"){en=/^en/i.test(p?.locale||"");return{ready:true};}
if(m==="plugin.command"&&p?.command_id==="open"){callHost("host.stage.open",{id:"deck",state:{tip:pick()}});return{ok:true};}
if(m==="plugin.stage_action"){
if(p?.action==="next"){i++;const payload={tip:pick()};callHost("host.stage.emit",{id:"deck",event:"tip",payload});return payload;}
if(p?.action==="close"){callHost("host.stage.close",{id:"deck"});return{ok:true};}
}
return{ok:true};
});
```

File: `web/index.html`
```html
<!doctype html><html><meta charset="utf-8"><style>
body{margin:0;height:100vh;display:flex;flex-direction:column;font:15px/1.6 sans-serif;background:#f6f7f9;color:#181a1f}
body.dark{background:#16181d;color:#eceef2}
header{height:var(--stage-titlebar-height,44px);padding:0 var(--stage-inset-right,16px) 0 var(--stage-inset-left,80px);display:flex;align-items:center;justify-content:flex-end;--app-region:drag}
button{--app-region:no-drag;padding:6px 14px;border-radius:8px;cursor:pointer}
main{flex:1;display:grid;place-items:center;text-align:center}
</style><header><button id="c">Close</button></header><main><div><p id="tip"></p><button id="n">Next</button></div></main><script>
const bv=window.blockView;
(async()=>{
  const s=await bv.getInitState(),en=/^en/i.test(s.locale||"");
  if(s.dark)document.body.classList.add("dark");
  c.textContent=en?"Close":"关闭";n.textContent=en?"Next":"换一张";tip.textContent=s.tip||"";
  bv.onEvent(e=>{if(e?.event==="tip")tip.textContent=e.payload?.tip||"";if(e?.event==="theme.changed")document.body.classList.toggle("dark",!!e.payload?.dark);});
  n.onclick=()=>bv.invoke("next");c.onclick=()=>bv.close();
})();</script></html>
```
Stage + streaming: [Template 04](04-large-file-viewer.md).
<!-- recipe:end stages -->

<!-- recipe:start languages -->
## `languages` · Syntax Highlighting Languages
**Users say**: "Highlight .todo files and ```todo fenced code blocks."
**Key points**: **Zero `main.js`**: set `category: "language"`, `permissions: []`, and omit `entry`. Cap: 16; needs `extensions` or `filenames`; strict `grammar` JSON (<= 256 KiB); Go RE2 (**no lookahead**).

File: `manifest.json`
```json
{
"app":"blockmd","schema_version":1,"id":"recipe-languages","category":"language","version":"1.0.0","author":"Block",
"name":{"zh":"TODO 高亮","en":"TODO Highlight"},"summary":{"zh":"为 .todo 文件与代码块语法高亮。","en":"Zero-JS syntax highlighting for .todo."},
"permissions":[],
"contributes":{"languages":[{"id":"todo","name":{"zh":"TODO","en":"TODO"},"extensions":[".todo"],"filenames":["TODO.txt"],"aliases":["todo"],"grammar":"grammars/todo.json"}]},
"icon":{"view_box":"0 0 24 24","stroke_paths":["M6 3h9l4 4v14H6z"]}
}
```

File: `grammars/todo.json`
```json
{"schema_version":1,"line_comment":"#","initial_state":"root","states":{"root":[{"match":"#.*$","line_start":true,"token":"comment"},{"match":"\\[x\\]","token":"inserted"},{"match":"\\[ \\]","token":"keyword"},{"match":"@[A-Za-z0-9_-]+","token":"tag"},{"match":"[^\\s\\[@#]+","token":"text"},{"match":"[ \\t]+","token":"text"}]},"sample":"# Plan\n[ ] Ship @alice\n[x] Done @bob"}
```
Full grammar & 25 tokens: [Template 05](05-language-and-theme.md).
<!-- recipe:end languages -->

<!-- recipe:start themes -->
## `themes` · Theme Skins
**Users say**: "Apply a warm sand theme skin with a light/dark toggle."
**Key points**: **Requires `entry` (`main.js`)**; cap: 8; globally single-active; theme JSON (<= 512 KiB) is strictly decoded. Palette keys are strictly **PascalCase** (lowercase keys ignored); toggle via `host.ui.set_theme_skin`.

File: `manifest.json`
```json
{
"app":"blockmd","schema_version":1,"id":"recipe-themes","category":"appearance","version":"1.0.0","author":"Block",
"name":{"zh":"暖沙主题","en":"Warm Sand"},"summary":{"zh":"浅色与深色暖沙纸面皮肤。","en":"Warm sand light/dark theme skin."},
"entry":{"js":"main.js"},"surfaces":["settings_page"],
"contributes":{"themes":[{"id":"sand","title":{"zh":"暖沙","en":"Warm Sand"},"file":"themes/sand.json"}]},
"icon":{"view_box":"0 0 24 24","stroke_paths":["M4 4h16v16H4z","M12 12h.01"]}
}
```

File: `themes/sand.json`
```json
{"id":"sand","light":{"Shell":"#f4f1ea","Paper":"#faf7f0","Card":"#fdfbf6","Text":"#1d1b18","Accent":"#b45534"},"dark":{"Shell":"#24211c","Paper":"#1a1815","Card":"#24211c","Text":"#ece7dc","Accent":"#d97757"}}
```

File: `main.js`
```js
import{serve,callHost}from"/runtime/block-sdk.js";
let en=0;const tr=(z,e)=>en?e:z;
const page=(on)=>({title:tr("暖沙主题","Warm Sand"),cards:[{id:"s",items:[{kind:"switch",id:"on",label:tr("启用皮肤","Enable skin"),value:Boolean(on),autosave:"t"}]}]});
serve((m,p)=>{
if(m==="plugin.initialize"){en=/^en/i.test(p?.locale||"");return{ready:true};}
if(m==="plugin.render"&&p?.surface==="settings_page")return{page:page(p?.values?.on??Boolean(callHost("host.ui.theme_skin_state",{})?.enabled))};
if(m==="plugin.action"&&p?.surface==="settings_page"){
const on=Boolean(p?.values?.on);callHost("host.ui.set_theme_skin",{id:"sand",enabled:on});
return{ok:true,status:on?tr("已开","On"):tr("已关","Off"),page:page(on)};
}
return{ok:true};
});
```
Multi-preset & `shell_style`: [Template 05](05-language-and-theme.md).
<!-- recipe:end themes -->

<!-- recipe:start backdrops -->
## `backdrops` · Editor Backdrops
**Users say**: "Add a dot-paper backdrop behind the editor with column/full scope."
**Key points**: Cap: 8; globally single-active; `pattern`: `paper_dots`/`paper_grid`/`scatter`/`grid`/`watermark`/`corners`. **Validator note**: valid 24x24 `icon.stroke_paths` is required for ALL patterns; `opacity` clamps `0.03`–`0.25`.

File: `manifest.json`
```json
{
"app":"blockmd","schema_version":1,"id":"recipe-backdrops","category":"appearance","version":"1.0.0","author":"Block",
"name":{"zh":"点阵背景","en":"Dot Backdrop"},"summary":{"zh":"写作区底层铺点阵纸纹。","en":"Dot-paper backdrop behind editor."},
"entry":{"js":"main.js"},"surfaces":["settings_page"],
"contributes":{"backdrops":[{"id":"dots","title":{"zh":"点阵","en":"Dots"},"pattern":"paper_dots","scope":"editor","icon":{"view_box":"0 0 24 24","stroke_paths":["M4 4h16v16H4z","M12 12h.01"]}}]},
"icon":{"view_box":"0 0 24 24","stroke_paths":["M4 4h16v16H4z","M12 12h.01"]}
}
```

File: `main.js`
```js
import{serve,callHost}from"/runtime/block-sdk.js";
let en=0;const tr=(z,e)=>en?e:z;
const page=(s)=>({title:tr("点阵背景","Dot Backdrop"),cards:[{id:"b",items:[
{kind:"switch",id:"on",label:tr("显示底纹","Show dots"),value:Boolean(s.enabled),autosave:"a"},
{kind:"segmented",id:"sc",label:tr("范围","Scope"),value:s.scope==="window"?"window":"editor",options:[{value:"editor",label:tr("正文","Column")},{value:"window",label:tr("全区","Full")}],autosave:"a",visible_when:{control_id:"on",equals:true}},
]}]});
serve((m,p)=>{
if(m==="plugin.initialize"){en=/^en/i.test(p?.locale||"");return{ready:true};}
if(m==="plugin.render"&&p?.surface==="settings_page"){
const cur=callHost("host.ui.backdrop",{})||{enabled:false,scope:"editor"};
return{page:page({enabled:p?.values?.on??cur.enabled,scope:p?.values?.sc??cur.scope})};
}
if(m==="plugin.action"&&p?.surface==="settings_page"){
const enabled=Boolean(p?.values?.on),scope=p?.values?.sc==="window"?"window":"editor";
const next=callHost("host.ui.set_backdrop",{id:"dots",enabled,pattern:"paper_dots",scope});
return{ok:true,status:enabled?tr("已开","On"):tr("已关","Off"),page:page(next||{enabled,scope})};
}
return{ok:true};
});
```
<!-- recipe:end backdrops -->

<!-- recipe:start block_types -->
## `block_types` Meeting checklist

Type `/mtg` on an empty line and select Meeting checklist. Tick items in the note. A negative `order` places the item above built-ins. Disabling the plugin leaves an editable `meeting-tasks` fence.

File: `manifest.json`
```json
{
  "app":"blockmd","schema_version":1,"id":"recipe-block-types","category":"edit","version":"1.0.0","author":"Block",
  "name":{"zh":"会议清单","en":"Meeting checklist"},
  "summary":{"zh":"从斜杠菜单插入可勾选的清单。","en":"Insert a checklist from the slash menu."},
  "permissions":[],
  "contributes":{"block_types":[{
    "id":"meeting","language":"meeting-tasks","style":"checklist","order":-100,"keywords":["mtg"],
    "title":{"zh":"会议清单","en":"Meeting checklist"},
    "template":{"zh":"- [ ] 归档合同\n- [ ] 通知仓库","en":"- [ ] File contract\n- [ ] Notify warehouse"}
  }]},
  "icon":{"view_box":"0 0 24 24","stroke_paths":["M4 4H20V20H4Z","M8 12L11 15L16 9"]}
}
```

Declare up to eight types. Supply `id`, a lowercase `language` distinct from built-ins and a bilingual `title`. Optional fields include `template`, `icon`, `keywords` and `order`. The default `style` is `card`. Use `fields` for editable lines like `Client: Ocean`. No entry point is needed for a declarative plugin.
<!-- recipe:end block_types -->

<!-- recipe:start block_decorators -->
## `block_decorators` · Block Decorators

For a custom fence, use `{"id":"tasks","block_kind":"code","language":"daily","renderer":"render.js"}`. The default export of `render.js` can be `({code}) => ({rows: code.split('\\n').map((label, i) => ({label, line: i+1}))})`. Block handles web and mobile collaboration. For images, task rows and limits see `reference/manifest-and-ui-schema.md`.
**Users say**: "Render quotes tagged with a hidden HTML comment as callout cards."
**Key points**: Cap: 8; matches `<!-- <signature_prefix>:<kind> -->`; callouts: `note`/`tip`/`important`/`warning`/`caution`. Requires `entry` (`main.js`); includes a companion command to insert a tagged quote.

File: `manifest.json`
```json
{
"app":"blockmd","schema_version":1,"id":"recipe-block-decorators","category":"edit","version":"1.0.0","author":"Block",
"name":{"zh":"提示块装饰","en":"Callout Decorator"},"summary":{"zh":"带隐藏注释签名的引用块变提示卡。","en":"Render comment-tagged quotes as callouts."},
"entry":{"js":"main.js"},"permissions":["editor:write"],
"contributes":{"commands":[{"id":"ins","title":{"zh":"插入提示卡","en":"Insert Tip"}}],"block_decorators":[{"id":"tip","block_kind":"quote","signature_prefix":"recipe-block-decorators:card","default_callout":"tip","callout_by_kind":{"warn":"warning"},"empty_placeholder":{"zh":"写点提示","en":"Write a tip"}}]},
"icon":{"view_box":"0 0 24 24","stroke_paths":["M6 3h9l4 4v14H6z"]}
}
```

File: `main.js`
```js
import{serve,callHost}from"/runtime/block-sdk.js";
let en=0;const tr=(z,e)=>en?e:z;
serve((m,p)=>{
if(m==="plugin.initialize"){en=/^en/i.test(p?.locale||"");return{ready:true};}
if(m==="plugin.command"&&p?.command_id==="ins"){
const text="> "+tr("装饰提示块。","Decorated tip block.")+" <!-- recipe-block-decorators:card:tip -->\n";
callHost("host.editor.insert",{text,mode:"insert"});
return{ok:true,tone:"success",status:tr("已插入","Inserted")};
}
return{ok:true};
});
```
<!-- recipe:end block_decorators -->

<!-- recipe:start uri_handlers -->
## `uri_handlers` · Inbound URI Handlers
**Users say**: "Let a browser bookmarklet or external app trigger my plugin via `blockmd://plugin/<id>/clip?url=...`."
**Key points**: Cap: 16; `action` matches `^[a-z0-9][a-z0-9_-]{0,47}$` and must be unique per plugin; requires sensitive permission `events:uri`. Block routes `block://plugin/<id>/<action>` and `blockmd://plugin/<id>/<action>` to `plugin.uri({action, raw_url, path, query, query_all, fragment, timestamp})`.

File: `manifest.json`
```json
{
"app":"blockmd","schema_version":1,"id":"recipe-uri-handlers","category":"tools","version":"1.0.0","author":"Block",
"name":{"zh":"链接剪藏入口","en":"URI Clip Handler"},"summary":{"zh":"接收外部 blockmd:// 链接参数并提示。","en":"Receive external blockmd:// URI parameters."},
"entry":{"js":"main.js"},"permissions":["events:uri"],
"contributes":{"uri_handlers":[{"action":"clip","title":{"zh":"剪藏链接","en":"Clip Link"},"description":{"zh":"接收外部网页传入的 url 参数。","en":"Accept a url query parameter from external links."}}]},
"icon":{"view_box":"0 0 24 24","stroke_paths":["M6 3h9l4 4v14H6z"]}
}
```

File: `main.js`
```js
import{serve}from"/runtime/block-sdk.js";
let en=0;const tr=(z,e)=>en?e:z;
serve((m,p)=>{
if(m==="plugin.initialize"){en=/^en/i.test(p?.locale||"");return{ready:true};}
if(m==="plugin.uri"&&p?.action==="clip"){
const u=p?.query?.url||"";
return{ok:true,tone:"success",message:u?tr("已收到链接："+u,"Received link: "+u):tr("未提供 url 参数","Missing url parameter")};
}
return{ok:true};
});
```
<!-- recipe:end uri_handlers -->

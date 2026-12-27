<!-- ai-guide:skip-start -->
# 模板 06 · 24 种挂载点最小菜谱（每种 `contributes` 一个可直接运行的插件）

> [← 模板 05：语言与主题](05-language-and-theme.md) · [插件文档总览](../README.md) · [清单与 UI Schema](../reference/manifest-and-ui-schema.md)

---
<!-- ai-guide:skip-end -->

按大白话在下表选挂载点，照抄对应小节即可运行。覆盖全部 24 种 `manifest.contributes`；免声明权限（`ui:*`/`storage`/`system:notify`/`system:badge`）已省。只读 `file_viewers`、`languages`、独立代码块渲染器可省 `main.js`。

| 用户会怎么说 | 挂载点 | 推数据/控制用的 host API | 需声明的权限 |
| --- | --- | --- | --- |
| 快捷键/命令面板操作 | `commands` | `plugin.command` | 免声明（按动作加） |
| 右上角顶栏按钮与角标 | `titlebar_buttons` | `host.titlebar.set_button` | 免声明（`ui:titlebar`） |
| 笔记右上角「⋯」菜单 | `page_menu` | `plugin.command`（`note`） | 读文需 `notes:read` |
| 选中正文右键改写 | `editor_menu` | `host.editor.selection`/`insert` | `editor:read`、`editor:write` |
| 把模板放到斜杠菜单首行 | `slash_menu` | `plugin.command`、`host.editor.insert` | 插入正文需 `editor:write` |
| 右键文件树笔记/目录 | `sidebar_menu` | `plugin.command`（`note`/`folder`） | 复制需 `system:clipboard_write` |
| 右键标签页（含外部文件） | `tab_menu` | `plugin.command`（`file`） | `notes:path`、`system:clipboard_write` |
| 系统菜单栏常驻图标/拖放 | `menubar_items` | `host.menubar.set` | 示例需 `system:clipboard_read`、`system:clipboard_write` |
| 右侧滑出工具/草稿面板 | `panels` | `host.ui.open_panel`/`toggle_panel` | 免声明（`ui:panels`） |
| 文件树底部折叠卡片 | `sidebar_sections` | `host.ui.refresh`（`sidebar_section:`） | 示例需 `notes:read`、`events:workspace` |
| 居中表单/二次确认弹窗 | `dialogs` | `host.ui.open_dialog`/`close_dialog` | 免声明（`ui:notify`） |
| 嵌进内置设置页末尾的小卡 | `settings_sections` | `host.storage.get`/`set` | 免声明（`ui:settings`） |
| 底部状态栏实时字数 | `status_items` | `host.status.set` | 示例需 `notes:read`、`events:workspace`、`events:note_saved` |
| 文件树笔记行尾计数角标 | `file_badges` | `host.sidebar.set_badges` | 示例需 `notes:read`、`events:note_saved` |
| 笔记/文件夹自定义图标包 | `file_icons` | `host.sidebar.set_file_icons` | 免声明（`ui:sidebar`） |
| 文件树和搜索隐藏目录 | `ignored_dirs` | `host.sidebar.set_ignored_dirs` | 免声明（`ui:sidebar`） |
| 标签页预览 .csv/.epub | `file_viewers` | `window.blockView`（`readText`/`getFileUrl`） | 只读免权限免 `main.js` |
| 铺满窗口的自定义 HTML 应用 | `stages` | `host.stage.open`/`emit`/`close` | 免声明（`ui:commands`） |
| 特定后缀/代码块语法高亮 | `languages` | 无需 host API（纯声明式） | 必须 `permissions: []`、免 `main.js` |
| 浅色/深色护眼主题皮肤 | `themes` | `host.ui.set_theme_skin`/`theme_skin_state` | 免声明（`ui:appearance`） |
| 写作区底层铺点阵纸/水印 | `backdrops` | `host.ui.set_backdrop`/`backdrop` | 免声明（`ui:appearance`） |
| 自定义可编辑清单和表单 | `block_types` | 原生块与斜杠菜单 | 免声明 |
| 自定义代码块或提示卡 | `block_decorators` | 渲染器或注释签名 | 插入需 `editor:write` |
| 外部 `blockmd://plugin/<id>/<action>` 唤起 | `uri_handlers` | `plugin.uri` | 敏感权限 `events:uri` |

<!-- recipe:start commands -->
## `commands` · 命令/快捷键
**用户会这么说**：「按快捷键在光标处插入今天日期」「命令面板加个一键动作」。
**要点**：上限 64；绑定 `command` 才派发 `plugin.command`，顶栏按钮也可用 `panel` 直连面板。 非隐藏命令自动进**设置 -> 快捷键**；`hidden: true` 禁设 `shortcut`；避开宿主保留键（如 `cmd-s`）。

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
完整场景见 [模板 02](02-note-editor-ai.md)。
<!-- recipe:end commands -->

<!-- recipe:start titlebar_buttons -->
## `titlebar_buttons` · 顶栏按钮
**用户会这么说**：「右上角加个按钮开关面板，并在按钮上显示计数角标」。
**要点**：`command`/`panel` 必二选一（上限 3）；`host.titlebar.set_button` 改 `badge`（<= 3 字，`"dot"` 画点）与 `active`。 可选 `menu`（<= 8）仅固定时右键弹出；`ui:titlebar`/`ui:panels`/`storage` 免声明。 按钮命令要拿当前文件的**本机完整路径**须声明 `notes:path`（读 `context.file`），否则只有相对笔记名 `context.note`；复制到剪贴板还需 `system:clipboard_write`。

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
## `page_menu` · 页面⋯菜单
**用户会这么说**：「在笔记右上角三个点菜单里加个统计当前页字数的入口」。
**要点**：出现在所有页面右上角 `⋯` 菜单（上限 16）；与可见顶栏按钮同 `command` 时自动去重。 从 `context.note` 取当前笔记相对路径；读正文需声明 `notes:read`。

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
## `editor_menu` · 编辑器右键
**用户会这么说**：「在正文里选中文字点右键，一键加上高亮标记」。
在 Markdown 正文、源码和原生表格的右键菜单中最多添加 16 项。`editor:read` 提供选区，插入需要 `editor:write`。示例仅对 Markdown 正文加高亮。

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
## `slash_menu` 斜杠菜单

在 Markdown 空段输入 `/`，这条命令排在内置项之前。也可以输入 `、mtg`，按回车或点击「会议待办」插入一条待办。省略 `order` 就排在内置项之后。`hidden: true` 仅隐藏命令面板和快捷键设置中的命令。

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
## `sidebar_menu` · 文件树右键
**用户会这么说**：「右键左侧目录树里的笔记或文件夹，复制相对路径」。
**要点**：仅当前笔记本文件树生效（上限 16）；仅此处允许 `targets`（`note`/`folder`，默认 `["note"]`）。 笔记行填 `context.note`，目录行填 `context.folder`；`copy_text` 需 `system:clipboard_write`。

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
完整场景见 [模板 03](03-file-tree-and-open.md)。
<!-- recipe:end sidebar_menu -->

<!-- recipe:start tab_menu -->
## `tab_menu` · 标签页右键
**用户会这么说**：「右键顶部任意标签页，复制文件在硬盘上的完整路径」。
**要点**：挂载在标签栏右键菜单（上限 16），对笔记本外打开的文件同样生效。 声明 `notes:path` 后 `context.file` 带绝对路径（不读内容）；`copy_text` 需 `system:clipboard_write`。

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
## `menubar_items` · 系统菜单栏图标
**用户会这么说**：「在 Mac 系统菜单栏放图标，点菜单收剪贴板文字或拖文字上去存」。
**要点**：**图标坑**：仅绘 `stroke_paths`/`accent_paths`（只写 `fill_paths` 不可见）；上限 2，`command`/`menu` 互斥，`drop` 仅 macOS。 `input: "clipboard"` 必加 `system:clipboard_read`；`host.menubar.set` 推 <= 20 条动态项（`context.payload`）。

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
## `panels` · 右侧面板
**用户会这么说**：「在编辑区右边滑出一个随手草稿面板，边写边记灵感」。
**要点**：表面 `panel:<id>`（上限 8）；配命令调 `host.ui.toggle_panel` 或绑 `titlebar_buttons.panel` 打开。 外部变更调 `host.ui.refresh({ surface: "panel:pad" })`；`ui:panels`/`storage` 免声明。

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
## `sidebar_sections` · 左栏卡片
**用户会这么说**：「左侧目录树下面加个折叠卡片，列出最近改过的笔记，点击打开」。
**要点**：表面 `sidebar_section:<id>`（上限 4），支持 `collapsible`/`default_collapsed`；优先用 `log_list`/`kv`。 `events:workspace` 在 `note.opened` 调 `host.ui.refresh`；无头下 `host.notes.open` 返 `-32005`，建议 `try/catch`。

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
## `dialogs` · 弹窗
**用户会这么说**：「点命令后弹居中输入框填备忘，点保存关窗」「危险操作前二次确认」。
**要点**：表面 `dialog:<id>`（上限 16），`width` 限 `320`~`720`（默认 `460`）。 `host.ui.open_dialog({ id })` 弹出并返 `dialog_token`，完成后调 `host.ui.close_dialog({ id })` 关闭。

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
## `settings_sections` · 设置页区块
**用户会这么说**：「在设置 -> 外观页末尾加个每日写作目标开关，不用单独建一整页」。
**要点**：表面 `settings_section:<id>`（上限 8）；`tab` 限 `ai`/`appearance`/`folders`/`shortcuts`。 完整独立配置优先用 `surfaces: ["settings_page"]`；控件加 `autosave` 自动触发 `plugin.action`。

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
独立设置页见 [模板 01](01-single-file-tool.md)。
<!-- recipe:end settings_sections -->

<!-- recipe:start status_items -->
## `status_items` · 底部状态栏
**用户会这么说**：「底部状态栏实时显示当前笔记字数，切页和保存自动刷新」。
**要点**：上限 4；清单 `text`/`command`/`icon` 均可选，运行时调 `host.status.set` 更新。 `text <= 40` 禁 Emoji（`""` 隐藏），`tooltip <= 200`，切换笔记本清空。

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
## `file_badges` · 文件树角标
**用户会这么说**：「在左侧文件树每篇笔记右边标出还有几个未勾选待办」。
**要点**：清单最多 4 种（`id`+必填 `icon`），单行最多显 2 个；`host.sidebar.set_badges` 上限 512 条。 `text <= 4`、`tooltip <= 120` 禁 Emoji；键为相对 `/` 路径；支持 `patch: true` 与 `clear: true`。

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
## `file_icons` · 文件图标包
**用户会这么说**：「像 Notion 一样给侧栏笔记和文件夹点选换自定义图标」。
**要点**：上限 1 包，`pack` 严格解码（<= 512 KiB，1~16 分类，1~256 图标）；图标 `ref`/`spec` 二选一。 **默认值坑**：仅 `context_menu` 默认 `true`，`picker` 与 `sync_tabs` 默认 `false`，须显式设 `true`。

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
## `ignored_dirs` · 隐藏目录
**用户会这么说**：「隐藏 node_modules、.cache、dist 目录，并支持运行时追加」。
**要点**：最多 32 个**纯目录名**（1~128B，禁 `/`/`\`/`.`/`..`）；仍须配 `entry`（仅 `languages`/`file_viewers` 可省）。 `host.sidebar.set_ignored_dirs({ dirs })` 追加内存态列表（最多 32 个，重启清空）。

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
## `file_viewers` · 打开某种格式
**用户会这么说**：「点开 .csv 文件直接在标签页里用表格看，不切外部软件」。
**要点**：**纯声明式省 `main.js`**：只读查看器省略 `entry`、`permissions: []`，零进程运行 `web/` 离线页。 上限 16（1~32 扩展名），遵循文件显示设置，支持系统「打开方式」；`window.blockView.*` 须 `await`，大文件用 `getFileUrl()`。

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
大文件流式查看见 [模板 04](04-large-file-viewer.md)。
<!-- recipe:end file_viewers -->

<!-- recipe:start stages -->
## `stages` · 全屏网页舞台
**用户会这么说**：「做一个铺满窗口的灵感卡片舞台，自由排版并与后台双向通信」。
**要点**：全局单开离线 WebView，`entry` 须在 `web/`（上限 8，按 `Esc` 关）；`full_window: true` 注入 `--stage-titlebar-height` 与安全距。 `getInitState()` 将 `state` 键扁平摊到顶层（无 `state` 外壳）；`invoke(act)` 调 `plugin.stage_action`。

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
大文件流式舞台见 [模板 04](04-large-file-viewer.md)。
<!-- recipe:end stages -->

<!-- recipe:start languages -->
## `languages` · 语法高亮
**用户会这么说**：「给 .todo 文件和 ```todo 代码块加上彩色高亮」。
**要点**：**纯声明式免 `main.js`**：必设 `category: "language"`、`permissions: []`，省略 `entry`。 上限 16；至少配 `extensions` 或 `filenames`；`grammar` 严格解码（<= 256 KiB），Go RE2 **不支持前后瞻**。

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
完整语法与 25 个 `token` 见 [模板 05](05-language-and-theme.md)。
<!-- recipe:end languages -->

<!-- recipe:start themes -->
## `themes` · 主题皮肤
**用户会这么说**：「给界面换上护眼暖沙纸色主题，浅色深色一键开关」。
**要点**：**必须带 `entry`（`main.js`）**，上限 8，全局单选互斥；皮肤 JSON（<= 512 KiB）严格解码。 `light`/`dark` 色板键名严格 **PascalCase**（小写键被静默忽略）；经 `host.ui.set_theme_skin` 开关。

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
多预设与 `shell_style` 见 [模板 05](05-language-and-theme.md)。
<!-- recipe:end themes -->

<!-- recipe:start backdrops -->
## `backdrops` · 编辑区背景
**用户会这么说**：「给写作区铺点阵手账纸纹，可切正文列或整块编辑区」。
**要点**：上限 8，全局单选互斥；`pattern` 支持 `paper_dots`/`paper_grid`/`scatter`/`grid`/`watermark`/`corners`。 **校验注意**：所有 `pattern` 的 `icon` 均须带合法 24x24 `stroke_paths`；`opacity` 钳制 `0.03`~`0.25`。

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
## `block_types` 会议清单

在空行输入 `/mtg`，选择「会议清单」后直接勾选。负数 `order` 可排在内置项之前。停用插件后仍能编辑 `meeting-tasks` 围栏中的文字。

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

每个插件最多 8 种。必填 `id`、不与内置语言冲突的小写 `language` 和双语 `title`。可选 `template`、`icon`、`keywords`、`order`。`style` 默认为 `card`。用 `fields` 可直接编辑 `客户：远洋` 等字段。只使用这些声明时无需入口文件。
<!-- recipe:end block_types -->

<!-- recipe:start block_decorators -->
## `block_decorators` · 特殊块装饰

自定义代码块使用 `{"id":"tasks","block_kind":"code","language":"daily","renderer":"render.js"}`。`render.js` 默认导出同步函数 `({code}) => ({rows: code.split('\\n').map((label, i) => ({label, line: i+1}))})`。Block 自动同步到网页和手机。图片、任务行及限制见 `reference/manifest-and-ui-schema.md`。
**用户会这么说**：「让带插件隐藏 HTML 注释签名的引用块自动显示成彩色提示卡」。
**要点**：上限 8；匹配 `<!-- <signature_prefix>:<kind> -->`，`default_callout`/`callout_by_kind` 限 `note`/`tip`/`important`/`warning`/`caution`。 仍须配 `entry`（`main.js`）；本例附伴生命令一键插入带签名引用块。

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
## `uri_handlers` · 入站链接路由
**用户会这么说**：「让浏览器书签或外部应用点 `blockmd://plugin/<id>/clip?url=...` 直接唤起我的插件」。
**要点**：上限 16；`action` 匹配 `^[a-z0-9][a-z0-9_-]{0,47}$` 且同插件唯一；必须声明敏感权限 `events:uri`。宿主将 `block://plugin/<id>/<action>` 与 `blockmd://plugin/<id>/<action>` 路由到 `plugin.uri({action, raw_url, path, query, query_all, fragment, timestamp})`。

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

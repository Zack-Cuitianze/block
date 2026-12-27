package plugins

const mindMapSelectionResult = `{ note: string; block: number; sheet: number; layout: "both" | "right" | "left" | "timeline" | "org"; selection_token: string; selected_ids: number[]; nodes: Array<{ id: number; parent_id: number; text?: string }> }`

var mindMapExpected = APIFieldSpec{
	Name: "expected_selection", Type: "string", Required: true,
	Note: APIText{Zh: "传回上次导图调用的 selection_token。会话、版本、活动导图、画布页或选区变化时重新读取。", En: "Pass selection_token from the last mind map call. Read again if the session, revision, map, sheet or selection changes."},
}

var hostMethodSpecsCommandsAndMaps = []HostMethodSpec{
	{
		Method: "host.commands.list", Permission: "commands:execute",
		Summary: APIText{Zh: "列出可调用的内置命令和其他插件主动开放的可见命令。", En: "List supported built-ins and visible commands explicitly shared by other plugins."},
		Returns: "{ commands: Array<{ plugin_id?: string; command_id: string; title: string; available: boolean; reason?: string }> }",
		Notes: []APIText{
			{Zh: "检查 host_commands。commands:execute 需要用户授权，注册菜单的 ui:commands 不授予执行权。available 为 false 时查看 reason，执行时再次检查。", En: "Check host_commands. commands:execute requires consent. Registering menus via ui:commands grants no execution rights. Check reason if available is false. The host rechecks before running."},
			{Zh: "内置命令没有 plugin_id，支持 toggle_sidebar、command_palette、find、zoom_in、zoom_out、zoom_reset。其他插件须在 contributes.commands 对应项声明 allow_plugin_calls: true。隐藏、禁用、未开放和自己的命令不列出。", En: "Built-ins omit plugin_id. Supported IDs are toggle_sidebar, command_palette, find, zoom_in, zoom_out and zoom_reset. To share a command, set allow_plugin_calls: true on its contributes.commands entry. Hidden, disabled, private and own commands are omitted."},
		},
		Example: `const { commands } = callHost("host.commands.list", {});`,
	},
	{
		Method: "host.commands.execute", Permission: "commands:execute",
		Summary: APIText{Zh: "在用户触发的操作中执行一条允许的命令，等到命令完成。", En: "Run one allowed command during a user action and wait for completion."},
		Params: []APIFieldSpec{
			{Name: "command_id", Type: "string", Required: true, Note: APIText{Zh: "使用 host.commands.list 返回的可用命令 ID。", En: "Use an available command ID from host.commands.list."}},
			{Name: "plugin_id", Type: "string", Note: APIText{Zh: "内置命令省略此项，调用其他插件时使用列表里的 plugin_id。", En: "Omit for a built-in. Use the listed plugin_id to call another plugin."}},
		},
		Returns: "{ ok: true }",
		Notes: []APIText{
			{Zh: "跨插件调用只传 context.source = \"plugin\" 和 caller_plugin_id。目标不继承用户交互授权，不能继续调用命令。宿主不转交参数、路径、选区、命令结果中的消息和剪贴板操作。", En: "Cross-plugin calls receive only context.source = \"plugin\" and caller_plugin_id. No user gesture is delegated and the target cannot chain commands. The host does not forward arguments, paths, selections, result messages or clipboard actions."},
			{Zh: "目标的敏感权限只能是调用方也有的 notes:read、notes:write、notes:path、editor:read、editor:write、commands:execute。拒绝自调用、隐藏或不可用命令。目标繁忙报 -32006，不排队。跨插件最多 15 秒，仍受调用方剩余时间限制。", En: "Target sensitive permissions must be a subset of the caller’s notes:read, notes:write, notes:path, editor:read, editor:write and commands:execute. Self, hidden and unavailable calls are rejected. A busy target returns -32006 without queuing. The cross-plugin deadline is 15 seconds or the caller’s remaining time, whichever is shorter."},
		},
		Example: `callHost("host.commands.execute", { command_id: "find" });
callHost("host.commands.execute", { plugin_id: "my-tool", command_id: "refresh" });`,
	},
	{
		Method: "host.mindmap.selection", Permission: "editor:read",
		Summary: APIText{Zh: "读取当前内嵌或全屏思维导图画布的选区和布局。", En: "Read the selection and layout of the active inline or fullscreen mind map canvas."},
		Returns: mindMapSelectionResult,
		Notes: []APIText{
			{Zh: "检查 mindmap_selection。block 和 sheet 从 1 起算。nodes 按文档顺序列出未被折叠隐藏的节点，中心主题的 parent_id 为 0。只返回选中节点的 text，另有 notes:read 时可读笔记本内该画布的其他可见标题。", En: "Check mindmap_selection. block and sheet are one-based. nodes lists unfolded visible nodes in document order, with parent_id 0 for central topics. Only selected titles include text unless notes:read also allows other visible titles in a notebook."},
			{Zh: "selected_ids 首项为主选，空数组表示未选。ID 只在当前画布快照内有效。无活动画布、源码或大纲视图报 -32005。", En: "The first selected_ids entry is primary. An empty array means no selection. IDs belong to this canvas snapshot only. No active canvas, source view or outline view returns -32005."},
		},
		Example: `const map = callHost("host.mindmap.selection", {});`,
	},
	{
		Method: "host.mindmap.select", Permission: "editor:write",
		Summary: APIText{Zh: "更新活动导图的选区并返回新快照，不修改文件。", En: "Update the active canvas selection and return a fresh snapshot without changing the file."},
		Params:  []APIFieldSpec{mindMapExpected, {Name: "node_ids", Type: "number[]", Required: true, Note: APIText{Zh: "首项为主选。传 [] 清空。节点必须可见且不重复，否则整次拒绝。", En: "First ID is primary. Pass [] to clear. Every ID must be visible and unique or the entire request fails."}}},
		Returns: mindMapSelectionResult,
		Example: `const map = callHost("host.mindmap.selection", {});
callHost("host.mindmap.select", { expected_selection: map.selection_token, node_ids: [map.nodes[0].id] });`,
	},
	{
		Method: "host.mindmap.layout", Permission: "editor:write",
		Summary: APIText{Zh: "更改当前画布页的布局，记录撤销并返回新快照。", En: "Change the active sheet layout, record an undo step and return a fresh snapshot."},
		Params:  []APIFieldSpec{mindMapExpected, {Name: "layout", Type: `"both" | "right" | "left" | "timeline" | "org"`, Required: true}},
		Returns: mindMapSelectionResult,
		Notes: []APIText{
			{Zh: "写入 Markdown 导图元数据。草稿留在编辑器内，已有文件会尝试保存。只读、正在编辑或协作锁定时拒绝。选区过期或保存冲突报 -32006，请重新读取。", En: "Updates mind map metadata in Markdown. Drafts stay in the editor. Existing files are saved on change. Read-only, editing and locked canvases reject writes. Re-read after a stale selection or save conflict (-32006)."},
		},
		Example: `const map = callHost("host.mindmap.selection", {});
callHost("host.mindmap.layout", { expected_selection: map.selection_token, layout: "org" });`,
	},
}

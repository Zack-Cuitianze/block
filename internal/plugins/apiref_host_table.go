package plugins

var hostMethodSpecsTable = []HostMethodSpec{
	{
		Method: "host.table.read", Permission: "table:read",
		Summary: APIText{Zh: "读取活动表格的单元格或矩形区域。", En: "Read a cell or rectangular range from the active table."},
		Params: []APIFieldSpec{
			{Name: "row", Type: "number", Note: APIText{Zh: "首行。行列同时省略时从活动单元格开始。", En: "First row. Omit both coordinates to start at the active cell."}},
			{Name: "column", Type: "number", Note: APIText{Zh: "首列。行列按文件顺序从 1 起算，包含表头。", En: "First column. Coordinates use one-based file order, including the header."}},
			{Name: "rows", Type: "number", Note: APIText{Zh: "行数，默认 1。", En: "Height, default 1."}},
			{Name: "columns", Type: "number", Note: APIText{Zh: "列数，默认 1。", En: "Width, default 1."}},
			{Name: "expected_selection", Type: "string", Note: APIText{Zh: "续读时传回上次的 selection_token。", En: "Pass the previous selection_token when reading more cells."}},
		},
		Returns: "{ sheet: string; row: number; column: number; row_count: number; column_count: number; has_header: boolean; read_only: boolean; values: string[][]; display: string[][]; selection_token: string }",
		Notes: []APIText{
			{Zh: "检查 table_editor。用户触发命令后可读取 CSV、TSV、工作簿和原生插件表格。values 是编辑值，公式以 = 开头。display 是显示值。工作簿外 sheet 为空字符串。", En: "Check table_editor. A user action can read CSV, TSV, workbooks or native plugin grids. values contains edit strings including formulas starting with =. display contains formatted strings. sheet is empty outside workbooks."},
			{Zh: "row_count 和 column_count 为当前网格大小，包含空白格。一次最多 4096 格，编辑值和显示值合计不超过 4 MiB。", En: "row_count and column_count include blank grid cells. Read at most 4096 cells and 4 MiB of raw and displayed text per call."},
		},
		Example: `const grid = callHost("host.table.read", {row: 1, column: 1, columns: 2});`,
	},
	{
		Method: "host.table.edit", Permission: "table:write",
		Summary: APIText{Zh: "改写一个矩形区域，或插入、删除单行或单列并保存。", En: "Set a range or insert or delete one row or column and save."},
		Params: []APIFieldSpec{
			{Name: "op", Type: `"set" | "insert_row" | "delete_row" | "insert_column" | "delete_column"`, Required: true, Note: APIText{Zh: "插入位置在指定行或列之前。末尾追加时传总数加 1。", En: "Insert before the given row or column. Use the current count plus one to append."}},
			{Name: "expected_selection", Type: "string", Required: true, Note: APIText{Zh: "传入 host.table.read 的 selection_token。", En: "Use selection_token from host.table.read."}},
			{Name: "row", Type: "number", Note: APIText{Zh: "行操作和 set 必填，从 1 起算。", En: "One-based row for row operations and set."}},
			{Name: "column", Type: "number", Note: APIText{Zh: "列操作和 set 必填，从 1 起算。", En: "One-based column for column operations and set."}},
			{Name: "values", Type: "string[][]", Note: APIText{Zh: "仅 set 必填。矩形字符串数组，空串清空单元格。", En: "Required only for set. Rectangular string array. Empty strings clear cells."}},
		},
		Returns: "{ ok: true }",
		Notes: []APIText{
			{Zh: "同时声明 table:read 和 table:write。仅前台用户操作可用，一次最多 4096 格，请求不超过 4 MiB。工作表、版本或选区变化报 -32006，请重新读取。不可编辑只读文件。", En: "Declare both table:read and table:write. Requires a foreground user action. Limit each request to 4096 cells and 4 MiB. Read again on -32006 after a sheet, revision or selection change. Read-only files cannot be modified."},
			{Zh: "增删行列适用于分隔文本和简单 XLSX。工作簿含公式、合并区域、隐藏行列或图表等结构时，增删行列返回 -32004，保留原文件。仍可用 set 修改可编辑单元格。", En: "Insert or delete rows and columns in delimited text and simple XLSX files. For workbooks with formulas, merges, hidden rows or columns, charts or other complex structures, these operations return -32004 and leave the file intact. Use set to update editable cells."},
		},
		Example: `const grid = callHost("host.table.read", {});
if (!grid.read_only) callHost("host.table.edit", {
  op: "set", row: grid.row, column: grid.column, values: [["42"]],
  expected_selection: grid.selection_token
});`,
	},
}

// The relay chooses a language for each page request, including the first paint.
// The embedded Go editor reads the same lang attribute.
const english = document.documentElement.lang === 'en'
export const tr = (zh, en) => (english ? en : zh)

// Folder-open errors from existing hosts are text, not error codes. Translate
// only protocol messages, never note titles, paths, or participant names.
export function folderOpenError(reason) {
  switch (reason) {
    case '文件路径无效':
      return tr(reason, 'Invalid file path.')
    case '不允许访问文件夹外的路径':
    case '路径超出共享文件夹范围':
      return tr(reason, 'This note is outside the shared folder.')
    case '不允许访问隐藏路径':
      return tr(reason, 'Hidden files and folders aren’t shared.')
    case '仅支持协同编辑 Markdown 笔记':
      return tr(reason, 'Only Markdown notes can be shared.')
    case '笔记不存在或已被移除':
      return tr(reason, 'This note no longer exists or has been removed.')
    case '打开笔记超时，请重试':
      return tr(reason, 'The note took too long to open. Try again.')
    case '无法读取笔记文件':
      return tr(reason, 'The host couldn’t read this note.')
    default:
      return tr('无法打开笔记，请重试。', 'Couldn’t open this note. Try again.')
  }
}

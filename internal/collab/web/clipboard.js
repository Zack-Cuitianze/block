import { base, encode, unbase } from './crypto.js'
import { tr } from './i18n.js'

const imageType = /^image\/(png|jpeg|gif|webp|bmp)$/
const fileTypes = new Map(Object.entries({
  mp4: 'video/mp4', webm: 'video/webm', mov: 'video/quicktime', mp3: 'audio/mpeg',
  wav: 'audio/wav', m4a: 'audio/mp4', pdf: 'application/pdf',
}))

function fileFor(item, data, index) {
  let bytes, type
  if (item.inline) {
    const comma = item.inline.indexOf(',')
    type = item.inline.slice(5, comma).split(';')[0].toLowerCase()
    if (!imageType.test(type) && type !== 'image/svg+xml') throw Error()
    bytes = unbase(item.inline.slice(comma + 1))
  } else {
    const view = JSON.parse(new TextDecoder().decode(data.raw ?? data))
    if (data.image || view.image) {
      if (!imageType.test(view.mime)) throw Error()
      type = view.mime
      bytes = data.image || unbase(view.image)
    } else if (view.svg) {
      type = 'image/svg+xml'
      bytes = encode(view.svg)
    } else if (view.file) {
      type = fileTypes.get(item.name.split('.').pop().toLowerCase()) || 'application/octet-stream'
      bytes = unbase(view.file)
    }
  }
  if (!bytes?.length) throw Error()
  const name = item.name || `image-${index + 1}.${type.split('/')[1].split('+')[0]}`
  return { file: new File([bytes], name, { type }), url: `data:${type};base64,${base(bytes)}` }
}

// LAN invitations use HTTP, where navigator.clipboard can be absent. Write
// files to the copy event along with self-contained HTML for rich editors
// that ignore file items. Keep the editor's source markup off the clipboard.
export function bindClipboard(input, previews, showHint, pasteSelection) {
  let active, handled, token, generation = 0
  function fill(event, result) {
    const data = event.clipboardData
    if (!data) return false
    event.preventDefault()
    data.clearData()
    if (result.html) data.setData('text/html', result.html)
    if (result.plain) data.setData('text/plain', result.plain)
    if (result.md) data.setData('text/markdown', result.md)
    token = result.token
    if (result.files) {
      for (const { file } of result.files) {
        try { data.items.add(file) } catch { break }
      }
      // Chromium can discard File items when committing a copy event. Offer
      // the bitmap directly, too, if the secure clipboard API is available.
      const png = !result.plain && result.files.length === 1 && result.files[0].file
      if (png?.type === 'image/png' && event.isTrusted && navigator.clipboard?.write && window.ClipboardItem) {
        const seq = generation
        queueMicrotask(async () => {
          if (seq !== generation || !document.hasFocus()) return
          try {
            await navigator.clipboard.write([new ClipboardItem({
              'image/png': png, 'text/html': new Blob([result.html], { type: 'text/html' }),
            })])
          } catch { /* the synchronous HTML is still available */ }
        })
      }
    }
    return true
  }

  // MyGo normally runs the command twice (keydown and browser copy) and
  // mirrors its last plain text. Dispatch it once with a separate transfer so
  // its cached text cannot overwrite the files or delete a pending selection.
  input.addEventListener('keydown', (e) => {
    if ((e.metaKey || e.ctrlKey) && !e.altKey && !e.shiftKey && /^[cx]$/i.test(e.key))
      e.stopImmediatePropagation()
  }, true)
  for (const name of ['copy', 'cut']) {
    input.addEventListener(name, (event) => {
      if (active || !event.clipboardData) return
      event.preventDefault()
      event.stopImmediatePropagation()
      generation++
      active = event
      handled = false
      try {
        const data = new DataTransfer()
        input.dispatchEvent(new ClipboardEvent(name, { clipboardData: data, cancelable: true }))
        // Other inputs, e.g. the title, retain their standard text behavior.
        if (!handled) for (const type of data.types) event.clipboardData.setData(type, data.getData(type))
      } finally {
        active = null
      }
    }, true)
  }
  input.addEventListener('paste', (event) => {
    // A same-editor paste can recover layout and table selections without
    // decoding megabytes of data URLs in the WASM event handler.
    if (!token || !event.clipboardData?.getData('text/html').includes(`data-block-copy="${token}"`)) return
    event.stopImmediatePropagation()
    event.preventDefault()
    pasteSelection(token)
  }, true)

  function write(result) {
    if (active) return fill(active, result)
    let written = false
    const copy = (event) => {
      event.stopImmediatePropagation()
      written = fill(event, result)
    }
    document.addEventListener('copy', copy, true)
    try {
      document.execCommand('copy')
    } finally {
      document.removeEventListener('copy', copy, true)
    }
    return written
  }

  return (id, plain, md, fragment, json, cutting) => {
    handled = true
    const seq = ++generation, room = previews.generation
    const current = () => seq === generation && room === previews.generation
    const fail = () => {
      if (current()) showHint(tr('未能复制全部文件，已保留原内容', 'Could not copy all files. The original content is unchanged.'))
    }
    try {
      if (!id) return write({ plain, md, html: fragment })
      const items = JSON.parse(json), sources = []
      // Count occurrences, including duplicates. A failed or oversized batch
      // must never result in a partial clipboard or a destructive cut.
      let budget = (64 << 20) - fragment.length
      const append = (value) => {
        const size = value?.size ?? value?.length
        if (!size || size <= 2 || (budget -= size) < 0) throw Error()
        sources.push(value)
      }
      const build = () => {
        const files = items.map((item, i) => fileFor(item, sources[i], i))
        const html = fragment.replace(/(src|href)="block-asset:(\d+)"/g, (_, attr, i) => `${attr}="${files[i].url}"`)
        return { files, html: `<div data-block-copy="${id}">${html}</div>`, plain, token: id }
      }
      while (sources.length < items.length) {
        const item = items[sources.length], value = item.inline || previews.originals.get(item.key)
        if (!value) break
        append(value)
      }
      if (sources.length === items.length) {
        if (write(build())) {
          showHint('')
          return true
        }
        fail()
        return false
      }
      const trusted = active?.isTrusted ?? true
      showHint(tr('正在准备所选文件…', 'Preparing selected files…'))
      const prepare = async () => {
        while (current() && sources.length < items.length) {
          const group = items.slice(sources.length, sources.length + 4)
          for (const source of await Promise.all(group.map((item) => item.inline || previews.load(item.key, true))))
            append(source)
        }
        if (!current() || !previews.online) return
        if (!cutting && trusted && document.hasFocus() && write(build())) showHint('')
        else showHint(cutting
          ? tr('文件已就绪，请再次剪切', 'Files are ready. Cut again.')
          : tr('文件已就绪，请再次复制', 'Files are ready. Copy again.'))
      }
      prepare().catch(fail)
    } catch {
      fail()
    }
    return false
  }
}

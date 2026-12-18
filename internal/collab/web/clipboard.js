import { base, encode, unbase } from './crypto.js'
import { tr } from './i18n.js'

const imageType = /^image\/(png|jpeg|gif|webp|bmp)$/
const selectionBudget = 64 << 20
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

// A LAN page has no Clipboard API. Chromium turns File items in a copy
// event into filenames, but its native Copy Image command writes a bitmap.
// An image document has that command even with no selection. Only frame a
// raster Blob, never HTML, SVG, a remote URL or an attachment.
function imageDocument({ url }) {
  const frame = document.createElement('iframe')
  frame.setAttribute('sandbox', 'allow-same-origin')
  frame.setAttribute('aria-hidden', 'true')
  frame.tabIndex = -1
  frame.className = 'fixed'
  frame.width = frame.height = '1'
  frame.style.visibility = 'hidden'
  // Navigate only to a fixed one-pixel GIF. The guest image is decoded
  // once as an img source, never as the document itself.
  const pixel = unbase('R0lGODlhAQABAIAAAAAAAP///ywAAAAAAQABAAACAUwAOw==')
  const blob = URL.createObjectURL(new Blob([pixel], { type: 'image/gif' }))
  const marker = `;block-copy=${blob.slice(blob.lastIndexOf('/') + 1)};`
  let loaded = false
  const ready = new Promise(resolve => {
    frame.onload = async () => {
      try {
        const doc = frame.contentDocument
        const img = doc?.images[0]
        if (!img || doc.contentType !== 'image/gif') return
        // Native copy also writes HTML. Keep it self-contained after the
        // Blob is revoked, and keep the original bytes for rich targets.
        doc.title = 'image'
        img.src = url.replace(';base64,', marker + 'base64,')
        await img.decode()
        loaded = img.naturalWidth > 0
      } catch {
        // A failed decode leaves the ordinary rich clipboard available.
      } finally {
        resolve()
      }
    }
    frame.src = blob
    document.body.append(frame)
  })
  return {
    marker, ready,
    copy() {
      if (!loaded || !frame.isConnected || !document.hasFocus()) return false
      const focus = document.activeElement
      try {
        frame.contentWindow.focus()
        return frame.contentDocument.execCommand('copy')
      } catch {
        return false
      } finally {
        focus?.focus({ preventScroll: true })
      }
    },
    close() {
      frame.remove()
      URL.revokeObjectURL(blob)
    },
  }
}

export function bindClipboard(input, previews, showHint, command) {
  let active, handled, token, imageMarker, batch, generation = 0
  let selectedKey, staged, stagedSource, lightbox, warmup, preparing = false
  const secureWrite = navigator.clipboard?.write && window.ClipboardItem

  function endPreparation() {
    if (preparing) showHint('')
    preparing = false
  }
  // After leaving the page the user may have copied something elsewhere.
  // Keep warming the cache, but never overwrite that clipboard on return.
  window.addEventListener('blur', endPreparation)

  // One selected image at most. Do not decode every preview a second time
  // during scrolling. A change of selection or note invalidates the load.
  function stage(source, image) {
    if (staged && source === stagedSource) return staged
    staged?.close()
    stagedSource = source
    staged = imageDocument(image)
    return staged
  }
  function clearImage() {
    clearTimeout(warmup)
    warmup = null
    staged?.close()
    staged = stagedSource = selectedKey = null
  }
  previews.paused = () => {
    endPreparation()
    clearImage()
    token = imageMarker = batch = null
    lightbox = false
  }
  async function selectImage(key, expanded, keys) {
    lightbox = expanded
    if (key && key === selectedKey) return
    clearImage()
    // Wait for the drag to settle. Warm only the bounded original cache,
    // with two requests at a time and no additional bitmap decodes.
    if (keys) {
      const timer = warmup = setTimeout(async () => {
        const pending = [...new Set(keys.split(','))]
        let budget = selectionBudget
        while (warmup === timer && !preparing && previews.online && pending.length && budget > 0) {
          const group = await Promise.all(pending.splice(0, 2).map(k => previews.load(k, true)))
          for (const data of group) budget -= data?.size ?? data?.length ?? 0
        }
      }, 100)
      return
    }
    if (secureWrite || !key) return
    selectedKey = key
    const room = previews.generation
    try {
      const inline = key.startsWith('data:') ? key : null
      if (inline && (inline.length > (10 << 20) || !inline.includes(';base64,'))) return
      const source = inline || await previews.load(key, true)
      if (!source || room !== previews.generation || selectedKey !== key) return
      const image = fileFor({ inline, name: 'image' }, source, 0)
      if (imageType.test(image.file.type)) stage(source, image)
    } catch { /* Unavailable images are reported at copy time. */ }
  }

  function fill(event, result) {
    const data = event.clipboardData
    if (!data) return false
    event.preventDefault()
    data.clearData()
    token = result.token
    imageMarker = batch = null
    const image = result.image
    if (image && event.isTrusted) {
      const seq = generation, room = previews.generation
      const current = () => seq === generation && room === previews.generation && document.hasFocus()
      if (secureWrite && image.file.type === 'image/png') {
        queueMicrotask(async () => {
          if (!current()) return
          try {
            await navigator.clipboard.write([new ClipboardItem({
              'image/png': image.file, 'text/html': new Blob([result.html], { type: 'text/html' }),
            })])
          } catch { /* the synchronous HTML is still available */ }
        })
      } else {
        const doc = stage(result.source, image)
        const copy = () => {
          if (current() && doc.copy()) {
            imageMarker = doc.marker
            return true
          }
          return false
        }
        // Leave the outer copy event empty on success. Writing it as well
        // would replace the image with text after the command returns.
        if (copy()) return true
        doc.ready.then(() => {
          if (doc === staged && document.activeElement === input && navigator.userActivation?.isActive) copy()
        })
      }
    }
    if (result.html) data.setData('text/html', result.html)
    if (result.md) data.setData('text/markdown', result.md)
    if (result.files) {
      for (const { file } of result.files) {
        try { data.items.add(file) } catch { break }
      }
    }
    // Chromium on LAN HTTP keeps custom copy data but drops the File items.
    // A running desktop Block can turn this exact batch into native files.
    // Keep the self-contained HTML for browsers without the desktop app.
    if (event.isTrusted && result.batch) {
      try {
        data.setData('application/x-block-collab-images', token)
        batch = result.files.map(({ file }, i) => ({
          name: `image-${i + 1}-${token.slice(0, 12)}.${file.type.slice(6)}`, size: file.size,
        }))
      } catch { /* custom formats are optional */ }
    }
    // Must come last. Otherwise Chromium replaces even real selected text
    // with the name of the last file while committing the copy event.
    if (result.files || result.plain) data.setData('text/plain', result.plain || '')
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
      endPreparation()
      generation++
      active = event
      handled = false
      try {
        if (lightbox) {
          if (name === 'copy') command('copyLightbox')
          return
        }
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
    // The OS still holds the previous clipboard while files are in flight.
    // Pasting it now would replace the selected blocks with stale content.
    if (preparing) {
      event.stopImmediatePropagation()
      event.preventDefault()
      return
    }
    // A same-editor paste can recover layout and table selections without
    // decoding megabytes of data URLs in the WASM event handler.
    if (!token || !event.clipboardData) return
    const data = event.clipboardData
    // Chromium exposes only Files for a native file paste. Recover this
    // invitation's widths and alignment only for our complete ordered batch.
    const ownFiles = batch && data.files.length === batch.length &&
      batch.every(({ name, size }, i) => data.files[i].name === name && data.files[i].size === size)
    const html = ownFiles ? '' : data.getData('text/html')
    if (!ownFiles && !html.includes(`data-block-copy="${token}"`) && !(imageMarker && html.includes(imageMarker))) return
    event.stopImmediatePropagation()
    event.preventDefault()
    command('pasteSelection', token)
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

  function copySelection(id, plain, md, fragment, json, cutting) {
    handled = true
    endPreparation()
    const seq = ++generation, room = previews.generation
    const current = () => seq === generation && room === previews.generation
    const fail = () => {
      if (!current()) return
      preparing = false
      showHint(tr('未能复制全部文件，已保留原内容', 'Could not copy all files. The original content is unchanged.'))
    }
    try {
      if (!id) return write({ plain, md, html: fragment })
      const items = JSON.parse(json), sources = []
      // Count occurrences, including duplicates. A failed or oversized batch
      // must never result in a partial clipboard or a destructive cut.
      let budget = selectionBudget - fragment.length
      const append = (value) => {
        const size = value?.size ?? value?.length
        if (!size || size <= 2 || (budget -= size) < 0) throw Error()
        sources.push(value)
      }
      const build = () => {
        const files = items.map((item, i) => fileFor(item, sources[i], i))
        const html = fragment.replace(/(src|href)="block-asset:(\d+)"/g, (_, attr, i) => `${attr}="${files[i].url}"`)
        // Keep tables, links and mixed selections as rich content even if
        // they contain just one image and no visible text.
        const single = !plain && files.length === 1 && imageType.test(files[0].file.type) &&
          /^(?:<p(?: align="[^"]*")?>)?<img [^>]*>(?:<\/p>)?$/.test(fragment)
        const batch = !plain && files.length > 1 && files.length <= 64 &&
          files.every(({ file }) => imageType.test(file.type)) &&
          !fragment.replace(/<p(?: align="[^"]*")?>|<\/p>|<img src="block-asset:\d+"[^>]*>/g, '').trim()
        const count = batch ? ` data-block-images="${files.length}"` : ''
        return { files, html: `<div data-block-copy="${id}"${count}>${html}</div>`, plain, token: id, batch,
          image: single ? files[0] : null, source: sources[0] }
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
      preparing = true
      showHint(tr('正在准备所选文件…', 'Preparing selected files…'), true)
      const prepare = async () => {
        while (current() && sources.length < items.length) {
          const group = items.slice(sources.length, sources.length + 4)
          for (const source of await Promise.all(group.map((item) => item.inline || previews.load(item.key, true))))
            append(source)
        }
        if (!current() || !previews.online) return
        const canWrite = preparing && !cutting && trusted && document.hasFocus()
        preparing = false
        if (canWrite && write(build())) showHint('')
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
  copySelection.selectImage = selectImage
  return copySelection
}

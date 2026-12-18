import * as Y from 'yjs'
import { simpleDiffString } from 'lib0/diff'
import { base, unbase } from './crypto.js'
import { bindClipboard } from './clipboard.js'
import { tr } from './i18n.js'
import { bindTouch, bindBarScroll } from './touch.js'

// Only the transport uses Yjs positions. The native editor works in UTF-16
// offsets, just like a desktop collaborator in the same room.
export function presence(doc, changed) {
  const text = doc.getText('md')
  const peers = new Map()
  let local = {},
    receive,
    scheduled = false,
    editStopTimer = null
  function relative(index) {
    return base(
      Y.encodeRelativePosition(Y.createRelativePositionFromTypeIndex(text, Math.min(text.length, index))),
    )
  }
  function absolute(encoded) {
    if (!encoded) return null
    const pos = Y.createAbsolutePositionFromRelativePosition(Y.decodeRelativePosition(unbase(encoded)), doc)
    return pos?.type === text ? pos.index : null
  }
  function refresh() {
    if (!receive || scheduled) return
    scheduled = true
    queueMicrotask(() => {
      scheduled = false
      const rows = []
      const now = Date.now()
      for (const [clientID, p] of peers) {
        try {
          const head = absolute(p.caretRelPos)
          if (head == null && !String(p.target || '').startsWith('title:')) continue
          const isEditing = Boolean(p.editing) && (!p._receivedAt || now - p._receivedAt <= 3400)
          rows.push({
            clientID,
            name: String(p.name || tr('访客', 'Guest')).slice(0, 32),
            colorHex: /^#[0-9a-f]{6}$/i.test(p.colorHex) ? p.colorHex : '#547dd0',
            anchor: head == null ? 0 : (absolute(p.selRelPos) ?? head),
            target: typeof p.target === 'string' ? p.target : '',
            head: head ?? 0,
            readOnly: p.role === 'view',
            editing: isEditing,
            editingAtMs: isEditing ? now : 0,
            activity: typeof p.activity === 'string' ? p.activity : '',
          })
        } catch {
          /* An expired relative position has no visible cursor. */
        }
      }
      receive('peers', JSON.stringify(rows))
    })
  }
  text.observe(refresh)
  return {
    attach(fn) {
      receive = fn
      refresh()
    },
    move(anchor, head, target, editing = false, activity = '') {
      clearTimeout(editStopTimer)
      const isEditing = Boolean(editing)
      const now = Date.now()
      const basePos = head < 0 ? {} : { caretRelPos: relative(head), selRelPos: relative(anchor), target }
      local = {
        ...basePos,
        editing: isEditing,
        editingAtMs: isEditing ? now : 0,
        activity: typeof activity === 'string' ? activity : '',
      }
      if (isEditing) {
        editStopTimer = setTimeout(() => {
          local = { ...local, editing: false, editingAtMs: 0 }
          changed()
        }, 2600)
      }
      changed()
    },
    cursor: () => local,
    list: () => [...peers.values()],
    receive(peer) {
      const joined = !peers.has(peer.peerId)
      peers.set(peer.peerId, { ...peer, _receivedAt: Date.now() })
      refresh()
      return joined
    },
    remove(id) {
      if (id) peers.delete(id)
      else peers.clear()
      refresh()
    },
  }
}

// Keep the editor's viewport above the software keyboard, including Safari's
// visual viewport, which can move without a layout viewport resize.
function fitViewport() {
  const viewport = window.visualViewport
  function fit() {
    document.body.style.height = `${viewport?.height ?? innerHeight}px`
    document.body.style.top = `${viewport?.offsetTop ?? 0}px`
  }
  viewport?.addEventListener('scroll', fit)
  viewport?.addEventListener('resize', fit)
  window.addEventListener('resize', fit)
  fit()
}

export async function loadEditor() {
  const go = new Go()
  const response = await fetch('./editor.wasm')
  if (!response.ok) throw Error('Cannot load editor')
  const { instance } =
    WebAssembly.instantiateStreaming && response.headers.get('content-type') === 'application/wasm'
      ? await WebAssembly.instantiateStreaming(response, go.importObject)
      : await WebAssembly.instantiate(await response.arrayBuffer(), go.importObject)
  return (page, failed) => {
    globalThis.blockPage = page
    go.run(instance).then(failed, failed)
  }
}

export function editor(text, awareness, previews, launch, ready, failed, onSummaries, selfPeerId, showHint) {
  let copySelection
  let currentText = text
  let currentAwareness = awareness
  let receive,
    writable = false
  fitViewport()
  const local = Symbol('native-editor')
  const onTextObserve = (event, transaction) => {
    if (transaction.origin !== local) receive?.('document', currentText.toString())
  }
  currentText.observe(onTextObserve)
  previews.changed = () => receive?.('catalog', JSON.stringify(previews.catalog))
  launch(
    {
      document: () => currentText.toString(),
      ready(fn) {
        receive = fn
        if (selfPeerId) fn('self', selfPeerId)
        fn('access', writable)
        fn('document', currentText.toString())
        currentAwareness.attach((...args) => receive?.(...args))
        previews.changed()
        const canvas = document.querySelector('#mygo canvas')
        canvas.setAttribute('aria-label', tr('笔记正文', 'Note content'))
        bindTouch(canvas)
        bindBarScroll(document.querySelector('header'), canvas, (dy, precise) => receive?.('scroll', dy, precise))
        const input = document.querySelector('#mygo textarea')
        input.setAttribute('aria-label', tr('笔记输入', 'Note input'))
        copySelection = bindClipboard(input, previews, showHint, (...args) => receive?.(...args))
        ready()
      },
      change(md) {
        if (!writable) return
        const { index, remove, insert } = simpleDiffString(currentText.toString(), md)
        currentText.doc.transact(() => {
          if (remove) currentText.delete(index, remove)
          if (insert) currentText.insert(index, insert)
        }, local)
      },
      cursor: (...args) => currentAwareness.move(...args),
      selectImage: (...args) => copySelection?.selectImage(...args),
      summaries(raw) {
        if (onSummaries) {
          try {
            onSummaries(JSON.parse(raw))
          } catch {}
        }
      },
      history() {},
      copySelection: (...args) => copySelection(...args),
      async preview(id, key, asset) {
        const data = await previews.load(key, asset)
        receive?.('preview', id, data?.raw ?? data, data?.image, data?.size)
      },
      async bitmap(id, bytes, pixels) {
        const result = await previews.bitmap(id, bytes, pixels)
        receive?.('bitmap', id, result.rgba, result.width, result.height)
      },
      async attachment(key) {
        try {
          const data = await previews.load(key, true)
          if (!data) throw Error()
          const { file, title } = JSON.parse(new TextDecoder().decode(data))
          if (!file || !title) throw Error()
          const link = document.createElement('a')
          link.download = title.replace(/[\\/]/g, '_')
          link.href = URL.createObjectURL(new Blob([unbase(file)], { type: 'application/octet-stream' }))
          link.click()
          setTimeout(() => URL.revokeObjectURL(link.href), 60000)
        } catch {
          const hint = document.getElementById('hint')
          hint.textContent = tr(
            '此附件暂时无法下载',
            'This attachment isn’t available to download right now.',
          )
          setTimeout(() => {
            hint.textContent = ''
          }, 3000)
        }
      },
      open(url) {
        if (/^https?:\/\//i.test(url)) window.open(url, '_blank', 'noopener,noreferrer')
      },
    },
    () => {
      // Once Go exits, calling its event handler would hide the retry UI
      // behind a second exception while the transport is shutting down.
      receive = null
      failed()
    },
  )
  const setEditable = (enabled) => {
    writable = enabled
    receive?.('access', writable)
  }
  setEditable.jumpPeer = (clientID) => {
    if (clientID) receive?.('jumpPeer', clientID)
  }
  setEditable.rebind = (nextText, nextAwareness) => {
    currentText.unobserve(onTextObserve)
    currentAwareness.attach(null)
    currentText = nextText
    currentAwareness = nextAwareness
    currentText.observe(onTextObserve)
    if (receive) {
      receive('resetPreviews')
      receive('document', currentText.toString())
      receive('access', writable)
      currentAwareness.attach((...args) => receive?.(...args))
      previews.changed()
    }
  }
  return setEditable
}

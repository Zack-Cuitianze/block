import * as Y from 'yjs'
import { baseURL, deriveGuestIdentity, encode, random, roomCrypto } from './crypto.js'
import { editor, loadEditor, presence } from './editor.js'
import { tr, folderOpenError } from './i18n.js'
import { PreviewStore } from './previews.js'

const byId = (id) => document.getElementById(id)
const params = new URLSearchParams(location.hash.slice(1))
const rootRoom = params.get('room')
const rootKey = params.get('key')
const initialRole = rootKey?.startsWith('ro1.') || params.get('role') === 'view' ? 'view' : 'edit'
const isFolderMode = params.get('scope') === 'folder'
const rootName =
  params.get('name') || (isFolderMode ? tr('共享文件夹', 'Shared folder') : tr('协同笔记', 'Shared note'))
const root = new URL('../', location.href)
const wsURL = new URL('ws', root)
wsURL.protocol = root.protocol === 'https:' ? 'wss:' : 'ws:'

function guestName(id) {
  return tr('访客 ', 'Guest ') + id.slice(-4).toUpperCase()
}

function loadDeviceIdentity() {
  const secretKey = 'block.collab.deviceSecret'
  const nickKey = 'block.collab.nickname'
  const colorKey = 'block.collab.color'
  let secret = ''
  let savedNick = ''
  let savedColor = ''
  try {
    secret = localStorage.getItem(secretKey) || ''
    if (!secret) {
      secret = baseURL(random(32))
      localStorage.setItem(secretKey, secret)
    }
    savedNick = (localStorage.getItem(nickKey) || '').trim()
    savedColor = (localStorage.getItem(colorKey) || '').trim()
    if (!/^#[0-9a-f]{6}$/i.test(savedColor)) {
      savedColor = ['#547dd0', '#bd5d36', '#8360be', '#16806a'][random(1)[0] % 4]
      localStorage.setItem(colorKey, savedColor)
    }
  } catch {
    secret = baseURL(random(32))
    savedColor = ['#547dd0', '#bd5d36', '#8360be', '#16806a'][random(1)[0] % 4]
  }
  const { guestId, guestToken } = deriveGuestIdentity(secret)
  return {
    guestId,
    guestToken,
    nickname: savedNick,
    colorHex: savedColor,
    saveNickname(next) {
      const cleaned = String(next || '')
        .trim()
        .slice(0, 24)
      this.nickname = cleaned
      try {
        if (cleaned) localStorage.setItem(nickKey, cleaned)
        else localStorage.removeItem(nickKey)
      } catch {
        /* ignore storage restrictions */
      }
    },
  }
}

function detectDeviceHint() {
  const ua = navigator.userAgent || ''
  let browser = '浏览器' // Wire label translated by the host (DeviceTags).
  if (/Edg\//i.test(ua)) browser = 'Edge'
  else if (/Chrome\//i.test(ua) && !/Chromium/i.test(ua)) browser = 'Chrome'
  else if (/Safari\//i.test(ua) && !/Chrome/i.test(ua)) browser = 'Safari'
  else if (/Firefox\//i.test(ua)) browser = 'Firefox'
  let os = ''
  if (/iPhone|iPad/i.test(ua)) os = 'iOS'
  else if (/Android/i.test(ua)) os = 'Android'
  else if (/Mac OS X/i.test(ua)) os = 'macOS'
  else if (/Windows/i.test(ua)) os = 'Windows'
  else if (/Linux/i.test(ua)) os = 'Linux'
  return os ? `${browser} · ${os}` : browser
}

const device = loadDeviceIdentity()
const deviceHint = detectDeviceHint()
const peerId = `web-${baseURL(random(9))}`
const identity = {
  peerId,
  guestId: device.guestId,
  get name() {
    return device.nickname || guestName(device.guestId)
  },
  get autoName() {
    return !device.nickname
  },
  colorHex: device.colorHex,
}

const decoder = new TextDecoder()
const remote = Symbol('remote')

// Active note session state (used for both single-note mode and currently open file in folder mode).
let room = rootRoom
let key = rootKey
let role = initialRole
let activeTitle = rootName
let activeRelPath = ''
let doc = new Y.Doc()
let text = doc.getText('md')
let awareness = presence(doc, scheduleCursor)
const peers = new Set()
const pending = new Map()

let socket, crypt, launch, setEditable, nextRetry, cursorTimer, deadline, hintTimer, switchNoticeTimer
let editorReady = false
let needsRebind = false
let online = false,
  finished = false,
  writable = false,
  epoch = 0,
  seq = 0,
  retries = 0

// Folder root session state (only active when scope=folder).
let folderSocket, folderCrypt, folderRetry, folderDeadline, folderPresenceTimer, presenceDecayTimer
let folderOnline = false
let folderEpoch = 0
let folderOpenSeq = 0
let folderManifest = null
let folderSidebarOpen = window.innerWidth >= 640
const collapsedDirs = new Set()
let pendingRelPath = ''
let peerSummaries = {}
const folderPeerPresence = new Map()

const previews = new PreviewStore((reqSeq, reqKey) =>
  send('preview_request', {
    seq: reqSeq,
    cipherPayload: crypt.seal(`request:${peerId}:${reqSeq}`, epoch, encode(reqKey)),
  }),
)

function attachDocListener(targetDoc) {
  targetDoc.on('update', (bytes, origin) => {
    if (origin === remote || !writable) return
    pending.set(++seq, bytes)
    if (online) sendUpdate(seq, bytes)
    connectedStatus()
  })
}
attachDocListener(doc)

function showHint(msg) {
  const el = byId('hint')
  if (!el) return
  clearTimeout(hintTimer)
  el.textContent = msg
  if (msg) {
    hintTimer = setTimeout(() => {
      el.textContent = ''
    }, 3200)
  }
}

// The relay sends a Chinese reason even when both parties use English.
function showRoleChange() {
  showHint(
    writable
      ? tr('发起人已允许编辑', 'The host gave you editing access.')
      : tr('发起人已切换为只读查看', 'The host switched you to read-only access.'),
  )
}

function message(status, description = '', retry = false) {
  byId('status').textContent = status
  byId('dot').style.color = online || folderOnline ? 'var(--color-link)' : ''
  byId('notice').hidden = !description
  byId('message').textContent = description
  byId('retry').hidden = !retry
}

function connectedStatus() {
  if (isFolderMode && !online) {
    if (!folderOnline) return
    if (!folderManifest)
      return message(tr('连接中…', 'Connecting…'), tr('正在加载文件夹目录…', 'Loading folder contents…'))
    const files = (folderManifest.entries || []).filter((e) => !e.isDir)
    if (files.length === 0)
      return message(
        tr('文件夹为空', 'Empty folder'),
        tr('此文件夹内暂无 Markdown 笔记。', 'This folder has no Markdown notes.'),
      )
    return message(tr('加载中…', 'Loading…'), tr('正在打开笔记…', 'Opening note…'))
  }
  if (!online) return
  if (!editorReady) return message(tr('打开中…', 'Opening…'), tr('正在打开笔记…', 'Opening note…'))
  const count = tr(`${peers.size} 人在线`, `${peers.size} online`)
  message(
    !writable
      ? tr(`只读，${count}`, `Read-only, ${count}`)
      : pending.size
        ? tr('同步中…', 'Syncing…')
        : count,
  )
}

function send(type, fields = {}) {
  if (socket?.readyState === WebSocket.OPEN)
    socket.send(JSON.stringify({ type, roomId: room, peerId, keyEpoch: epoch, ...fields }))
}

function sendFolder(type, fields = {}) {
  if (folderSocket?.readyState === WebSocket.OPEN)
    folderSocket.send(JSON.stringify({ type, roomId: rootRoom, peerId, keyEpoch: folderEpoch, ...fields }))
}

function sendUpdate(id, bytes) {
  send('sync_update', { seq: id, cipherPayload: crypt.seal('sync', epoch, bytes) })
}

function readPresence(cipher, frame) {
  const cursor = JSON.parse(decoder.decode(cipher.open('aware', frame.cipherPayload)))
  if (!cursor.peerId || cursor.peerId === peerId || cursor.peerId !== frame.peerId) return null
  // A custom name may look exactly like a generated guest name.
  if (cursor.autoName === true && typeof cursor.guestId === 'string') cursor.name = guestName(cursor.guestId)
  return cursor
}

function scheduleCursor() {
  if (isFolderMode && folderOnline) scheduleFolderPresence()
  if (cursorTimer || !online) return
  cursorTimer = setTimeout(() => {
    cursorTimer = null
    if (!online) return
    const cur = awareness.cursor()
    const cursor = {
      ...identity,
      role: writable ? 'edit' : 'view',
      ...cur,
      updatedAtMs: Date.now(),
    }
    send('awareness', { cipherPayload: crypt.seal('aware', epoch, encode(JSON.stringify(cursor))) })
  }, 65)
}

function scheduleFolderPresence() {
  if (!isFolderMode || !folderOnline || folderPresenceTimer) return
  folderPresenceTimer = setTimeout(() => {
    folderPresenceTimer = null
    if (!folderOnline) return
    const cur = awareness.cursor()
    const payload = {
      ...identity,
      role: writable ? 'edit' : 'view',
      activeRelPath: activeRelPath || pendingRelPath || '',
      editing: Boolean(cur.editing),
      editingAtMs: cur.editing ? Date.now() : 0,
      activity: cur.activity || '',
      updatedAtMs: Date.now(),
    }
    sendFolder('awareness', {
      cipherPayload: folderCrypt.seal('aware', folderEpoch, encode(JSON.stringify(payload))),
    })
  }, 100)
}

function armPresenceDecay() {
  clearTimeout(presenceDecayTimer)
  presenceDecayTimer = setTimeout(() => {
    renderPeerChips()
    updateFolderPresenceDots()
  }, 3500)
}

function renderPeerChips() {
  const container = byId('peer-chips')
  if (!container) return
  const now = Date.now()
  const activePeers = awareness.list()
  const items = []
  const seenIds = new Set()
  for (const p of activePeers) {
    seenIds.add(p.peerId)
    const isEditing = Boolean(p.editing) && (!p._receivedAt || now - p._receivedAt <= 3400)
    const name = p.name || tr('协作者', 'Collaborator')
    const summary =
      peerSummaries[p.peerId] ||
      (isEditing
        ? tr('正在编写', 'Editing')
        : p.role === 'view'
          ? tr('只读查看', 'Read-only')
          : tr('查看中', 'Viewing'))
    items.push({
      peerId: p.peerId,
      name: String(name).slice(0, 14),
      colorHex: /^#[0-9a-f]{6}$/i.test(p.colorHex) ? p.colorHex : '#3b82f6',
      editing: isEditing,
      summary,
      onClick: () => setEditable?.jumpPeer?.(p.peerId),
      title: tr(`点击定位到 ${name} 的位置`, `Jump to ${name}’s cursor`),
    })
  }
  if (isFolderMode && items.length < 2) {
    for (const [fid, fp] of folderPeerPresence) {
      if (seenIds.has(fid) || !fp.activeRelPath || fp.activeRelPath === activeRelPath) continue
      const isEditing = Boolean(fp.editing) && (!fp._receivedAt || now - fp._receivedAt <= 3400)
      const base =
        fp.activeRelPath
          .split('/')
          .pop()
          ?.replace(/\.(md|markdown|mdx)$/i, '') || fp.activeRelPath
      items.push({
        peerId: fid,
        name: String(fp.name || tr('协作者', 'Collaborator')).slice(0, 12),
        colorHex: /^#[0-9a-f]{6}$/i.test(fp.colorHex) ? fp.colorHex : '#3b82f6',
        editing: isEditing,
        summary: isEditing
          ? tr(`正在「${base}」编写`, `Editing “${base}”`)
          : tr(`查看「${base}」`, `Viewing “${base}”`),
        onClick: () => openFolderNote(fp.activeRelPath),
        title: tr(`点击切换到「${base}」`, `Switch to “${base}”`),
      })
      if (items.length >= 2) break
    }
  }
  container.innerHTML = ''
  if (items.length === 0) return
  for (const item of items.slice(0, 2)) {
    const btn = document.createElement('button')
    btn.type = 'button'
    btn.title = item.title
    btn.className =
      'inline-flex items-center gap-1.5 h-7 px-2.5 rounded-full text-xs border border-hair hover:bg-hair cursor-pointer transition-colors max-w-72 shrink-0'
    btn.style.borderColor = `${item.colorHex}66`
    btn.style.backgroundColor = `${item.colorHex}${item.editing ? '1c' : '0f'}`
    const dot = document.createElement('span')
    dot.className = 'size-2 rounded-full shrink-0' + (item.editing ? ' animate-pulse' : '')
    dot.style.background = item.colorHex
    const nameEl = document.createElement('span')
    nameEl.className = 'font-medium text-ink truncate max-w-20'
    nameEl.textContent = item.name
    const sumEl = document.createElement('span')
    sumEl.className = 'text-[11px] text-muted truncate'
    sumEl.textContent = item.summary
    btn.append(dot, nameEl, sumEl)
    btn.addEventListener('click', item.onClick)
    container.appendChild(btn)
  }
}

function closeNoteSocket() {
  clearTimeout(nextRetry)
  clearTimeout(deadline)
  clearTimeout(switchNoticeTimer)
  const old = socket
  socket = null
  old?.close()
  online = false
  previews.pause()
  peers.clear()
  peerSummaries = {}
  awareness.remove()
  renderPeerChips()
}

function pause(reason, terminal = false) {
  closeNoteSocket()
  if (terminal && isFolderMode) {
    clearTimeout(folderRetry)
    clearTimeout(folderDeadline)
    const oldFolder = folderSocket
    folderSocket = null
    oldFolder?.close()
    folderOnline = false
  }
  finished = terminal
  setEditable?.(false)
  if (pending.size) {
    reason += terminal
      ? tr('关闭页面前，请先复制尚未同步的改动。', ' Copy your unsynced changes before closing this page.')
      : tr(' 有改动尚未同步，请先保留此页面。', ' Some changes haven’t synced yet. Keep this page open.')
  }
  if (terminal) {
    byId('native').hidden = true
    byId('editor').hidden = true
    if (pending.size) {
      // Keep the local Markdown selectable even without clipboard permission.
      const draft = byId('draft')
      draft.value = text.toString()
      draft.hidden = false
    }
  }
  message(
    terminal ? tr('无法继续协同', 'Session unavailable') : tr('协同暂停', 'Sharing paused'),
    reason,
    !terminal,
  )
  if (!terminal) {
    nextRetry = setTimeout(
      isFolderMode ? connectFolder : connect,
      Math.min(15000, 1000 * 2 ** Math.min(retries++, 4)),
    )
  }
}

function fail(code) {
  if (code === 'host_stopped')
    return pause(
      tr(
        '发起人暂时离线，恢复后会自动连接。',
        'The host is offline. Block will reconnect automatically when the host is back.',
      ),
    )
  if (code === 'protocol_incompatible')
    return pause(
      tr('请让发起人更新 Block 和协同服务。', 'Ask the host to update Block and the collaboration server.'),
      true,
    )
  if (code === 'read_only_rejected') {
    writable = false
    pending.clear()
    setEditable?.(false)
    showHint(tr('当前为只读权限，无法修改内容', 'You have read-only access to this note.'))
    connectedStatus()
    return
  }
  if (code === 'passcode_rotated' || code === 'epoch_mismatch')
    return pause(
      tr('发起人已重置访问密码，请索取新链接。', 'The host reset the passcode. Ask for a new link.'),
      true,
    )
  if (code === 'guest_denied')
    return pause(tr('发起人已暂停你的访问权限。', 'The host paused your access.'), true)
  pause(
    tr('邀请已失效，请向发起人索取新链接。', 'This invitation has expired. Ask the host for a new link.'),
    true,
  )
}

function apply(payload) {
  Y.applyUpdate(doc, crypt.open('sync', payload), remote)
}

function joined(ack) {
  if (!ack?.accepted || !ack.webEditor || ack.roomId !== room || ack.negotiatedProtocol !== '1.3')
    return fail('protocol_incompatible')
  clearTimeout(switchNoticeTimer)
  epoch = ack.keyEpoch
  writable = ack.role === 'edit'
  if (ack.encryptedSnapshot) apply(ack.encryptedSnapshot)
  for (const update of ack.encryptedUpdates ?? []) apply(update)
  for (const id of ack.onlinePeerIds ?? []) peers.add(id)
  peers.add(peerId)
  byId('editor').hidden = false
  if (setEditable) {
    if (needsRebind && setEditable.rebind) {
      setEditable.rebind(text, awareness)
      needsRebind = false
    }
  } else {
    needsRebind = false
    setEditable = editor(
      text,
      awareness,
      previews,
      launch,
      () => {
        editorReady = true
        connectedStatus()
      },
      editorFailed,
      (sums) => {
        peerSummaries = sums || {}
        renderPeerChips()
      },
      peerId,
    )
  }
  setEditable(writable)
  online = true
  previews.resume()
  retries = 0
  if (writable) for (const [id, bytes] of pending) sendUpdate(id, bytes)
  connectedStatus()
  scheduleCursor()
}

function receive(frame) {
  if (frame.type === 'revoked' || frame.type === 'error') return fail(frame.error?.code)
  if (frame.roomId && frame.roomId !== room) return
  if (!online) {
    if (frame.type === 'hello_ack') joined(frame.helloAck)
    return
  }
  switch (frame.type) {
    case 'sync_update':
    case 'sync_step2':
      apply(frame.cipherPayload)
      break
    case 'preview': {
      if (frame.keyEpoch !== epoch || !previews.waiting.has(frame.seq)) break
      try {
        previews.accept(frame.seq, crypt.open(`preview:${peerId}:${frame.seq}`, frame.cipherPayload))
      } catch {
        previews.accept(frame.seq, null)
      }
      break
    }
    case 'sync_ack':
      pending.delete(frame.seq)
      connectedStatus()
      break
    case 'peer_left':
      peers.delete(frame.peerId)
      delete peerSummaries[frame.peerId]
      awareness.remove(frame.peerId)
      connectedStatus()
      renderPeerChips()
      break
    case 'role_changed': {
      const nextWritable = frame.roleChanged?.role === 'edit'
      const changed = writable !== nextWritable
      writable = nextWritable
      setEditable?.(writable)
      if (writable) {
        for (const [id, bytes] of pending) sendUpdate(id, bytes)
      } else {
        pending.clear()
      }
      if (changed) showRoleChange()
      connectedStatus()
      scheduleCursor()
      break
    }
    case 'awareness': {
      const cursor = readPresence(crypt, frame)
      if (!cursor) break
      if (awareness.receive(cursor)) {
        peers.add(cursor.peerId)
        scheduleCursor()
        connectedStatus()
      }
      if (cursor.editing) armPresenceDecay()
      renderPeerChips()
      break
    }
  }
}

function armDeadline() {
  clearTimeout(deadline)
  deadline = setTimeout(
    () => pause(tr('连接超时，正在重新连接。', 'The connection timed out. Reconnecting…')),
    online ? 26000 : 12000,
  )
}

function connect(silent = false) {
  if (!launch || finished || socket || !room || !key) return
  clearTimeout(nextRetry)
  if (!silent)
    message(
      tr('连接中…', 'Connecting…'),
      tr('正在连接发起人的 Block…', 'Connecting to the host’s Block app…'),
    )
  const ws = (socket = new WebSocket(wsURL))
  armDeadline()
  ws.onopen = () => {
    if (socket !== ws) return
    send('hello', {
      hello: {
        protocolMin: '1.3',
        protocolMax: '1.3',
        clientVersion: 'web',
        roomId: room,
        peerId,
        guestId: device.guestId,
        guestToken: device.guestToken,
        deviceHint,
        authToken: crypt.authToken,
        requestedRole: role,
      },
    })
  }
  ws.onmessage = (event) => {
    if (socket !== ws) return
    try {
      receive(JSON.parse(event.data))
      if (socket === ws) armDeadline()
    } catch (error) {
      console.warn('Block could not apply a collaboration message', error.name)
      pause(
        tr(
          '无法同步这篇笔记，请重新打开完整邀请链接。',
          'Couldn’t sync this note. Reopen the full invitation link.',
        ),
        true,
      )
    }
  }
  ws.onclose = (event) => {
    if (socket !== ws) return
    if (event.code === 4101)
      return pause(
        tr('发起人已结束协同，原链接已失效。', 'The host ended the session. This link no longer works.'),
        true,
      )
    if (event.code === 4102) return fail('host_stopped')
    if (isFolderMode && activeRelPath && folderOnline) {
      socket = null
      online = false
      openFolderNote(activeRelPath)
      return
    }
    pause(
      tr('暂时连不上发起人，网络恢复后会自动重试。', 'Can’t reach the host. Block will retry automatically.'),
    )
  }
}

// --- Folder sharing mode ---
function updateFolderSidebarVisibility() {
  if (!isFolderMode) return
  const sidebar = byId('folder-sidebar')
  const backdrop = byId('folder-backdrop')
  if (!sidebar) return
  sidebar.hidden = !folderSidebarOpen
  if (backdrop) backdrop.hidden = !folderSidebarOpen
}

function updateFolderBreadcrumb() {
  if (!isFolderMode) return
  const crumb = byId('folder-crumb')
  const textEl = byId('folder-crumb-text')
  if (!crumb || !textEl) return
  crumb.hidden = false
  const folderTitle = folderManifest?.rootName || rootName
  textEl.textContent =
    activeTitle && activeTitle !== folderTitle ? `${folderTitle} / ${activeTitle}` : folderTitle
  byId('title').textContent = activeTitle || folderTitle
  document.title = `${activeTitle || folderTitle} - Block`
}

function isDirAncestorCollapsed(relPath) {
  const parts = relPath.split('/')
  let acc = ''
  for (let i = 0; i < parts.length - 1; i++) {
    acc = acc ? `${acc}/${parts[i]}` : parts[i]
    if (collapsedDirs.has(acc)) return true
  }
  return false
}

function updateFolderActiveHighlight() {
  const tree = byId('folder-tree')
  if (!tree) return
  const current = pendingRelPath || activeRelPath
  for (const btn of tree.querySelectorAll('button[data-rel-path]')) {
    const isActive = btn.dataset.relPath === current
    btn.classList.toggle('bg-link/12', isActive)
    btn.classList.toggle('text-link', isActive)
    btn.classList.toggle('font-medium', isActive)
    btn.classList.toggle('text-ink', !isActive)
    btn.classList.toggle('hover:bg-hair', !isActive)
    const dot = btn.querySelector('[data-dot]')
    if (dot) {
      dot.classList.toggle('bg-link', isActive)
      dot.classList.toggle('bg-muted/40', !isActive)
    }
  }
}

function renderFolderTree() {
  const tree = byId('folder-tree')
  const rootTitleEl = byId('folder-root-title')
  const countEl = byId('folder-count')
  if (!tree || !folderManifest) return
  const prevScroll = tree.scrollTop
  if (rootTitleEl) rootTitleEl.textContent = folderManifest.rootName || rootName
  const entries = folderManifest.entries || []
  const fileCount = entries.filter((e) => !e.isDir).length
  if (countEl)
    countEl.textContent = tr(`${fileCount} 篇笔记`, fileCount === 1 ? '1 note' : `${fileCount} notes`)
  tree.innerHTML = ''
  if (fileCount === 0) {
    const empty = document.createElement('div')
    empty.className = 'px-3 py-6 text-center text-xs text-muted'
    empty.textContent = tr('此文件夹内暂无 Markdown 笔记', 'No Markdown notes in this folder')
    tree.appendChild(empty)
    return
  }
  const current = pendingRelPath || activeRelPath
  for (const entry of entries) {
    if (isDirAncestorCollapsed(entry.relPath)) continue
    const depth = entry.relPath.split('/').length - 1
    const btn = document.createElement('button')
    btn.type = 'button'
    btn.style.paddingLeft = `${10 + depth * 14}px`
    const isActive = !entry.isDir && entry.relPath === current
    btn.className =
      'w-full flex items-center gap-2 pr-2.5 py-1.5 rounded-lg text-left text-sm cursor-pointer transition-colors ' +
      (isActive ? 'bg-link/12 text-link font-medium' : 'text-ink hover:bg-hair')
    if (entry.isDir) {
      const collapsed = collapsedDirs.has(entry.relPath)
      const arrow = document.createElement('span')
      arrow.className = 'text-[10px] text-muted w-3 text-center shrink-0'
      arrow.textContent = collapsed ? '▸' : '▾'
      const label = document.createElement('span')
      label.className = 'truncate text-muted font-medium'
      label.textContent = entry.name
      btn.append(arrow, label)
      btn.addEventListener('click', () => {
        if (collapsedDirs.has(entry.relPath)) collapsedDirs.delete(entry.relPath)
        else collapsedDirs.add(entry.relPath)
        renderFolderTree()
      })
    } else {
      btn.dataset.relPath = entry.relPath
      const dot = document.createElement('span')
      dot.dataset.dot = '1'
      dot.className = 'size-1.5 rounded-full shrink-0 ' + (isActive ? 'bg-link' : 'bg-muted/40')
      const label = document.createElement('span')
      label.className = 'truncate flex-1 min-w-0'
      label.textContent = entry.name
      const peerSlot = document.createElement('span')
      peerSlot.dataset.peers = '1'
      peerSlot.className = 'flex items-center gap-1 shrink-0'
      btn.append(dot, label, peerSlot)
      btn.addEventListener('click', () => {
        openFolderNote(entry.relPath)
        if (window.innerWidth < 640) {
          folderSidebarOpen = false
          updateFolderSidebarVisibility()
        }
      })
    }
    tree.appendChild(btn)
  }
  tree.scrollTop = prevScroll
  updateFolderPresenceDots()
}

function updateFolderPresenceDots() {
  const tree = byId('folder-tree')
  if (!tree) return
  const now = Date.now()
  const byRel = new Map()
  for (const [, p] of folderPeerPresence) {
    if (!p.activeRelPath) continue
    if (!byRel.has(p.activeRelPath)) byRel.set(p.activeRelPath, [])
    byRel.get(p.activeRelPath).push(p)
  }
  for (const btn of tree.querySelectorAll('button[data-rel-path]')) {
    const slot = btn.querySelector('[data-peers]')
    if (!slot) continue
    const list = byRel.get(btn.dataset.relPath) || []
    slot.innerHTML = ''
    for (const p of list.slice(0, 3)) {
      const isEditing = Boolean(p.editing) && (!p._receivedAt || now - p._receivedAt <= 3400)
      const col = /^#[0-9a-f]{6}$/i.test(p.colorHex) ? p.colorHex : '#3b82f6'
      const dot = document.createElement('span')
      dot.className = 'size-2 rounded-full shrink-0' + (isEditing ? ' animate-pulse ring-2' : '')
      dot.style.background = col
      if (isEditing) dot.style.boxShadow = `0 0 0 2px ${col}44`
      const name = p.name || tr('协作者', 'Collaborator')
      dot.title = isEditing
        ? tr(`${name}，正在编写`, `${name} is editing`)
        : tr(`${name}，正在查看`, `${name} is viewing`)
      slot.appendChild(dot)
    }
  }
}

function openFolderNote(relPath) {
  if (!folderOnline || !relPath) return
  if (relPath === activeRelPath && online) return
  pendingRelPath = relPath
  updateFolderActiveHighlight()
  const reqSeq = ++folderOpenSeq
  const payload = encode(JSON.stringify({ relPath }))
  sendFolder('folder_open', {
    seq: reqSeq,
    cipherPayload: folderCrypt.seal('fopen', folderEpoch, payload),
  })
  clearTimeout(switchNoticeTimer)
  if (!editorReady) {
    if (!online) message(tr('打开中…', 'Opening…'), tr('正在加载笔记内容…', 'Loading note…'))
  } else {
    switchNoticeTimer = setTimeout(() => {
      if (pendingRelPath === relPath && !online) {
        byId('notice').hidden = false
        byId('message').textContent = tr('正在加载笔记内容…', 'Loading note…')
      }
    }, 280)
  }
}

function switchToChildNote(resp) {
  if (resp.error) {
    clearTimeout(switchNoticeTimer)
    updateFolderActiveHighlight()
    const error = folderOpenError(resp.error)
    if (online) showHint(error)
    else message(tr('无法打开笔记', 'Can’t open note'), error)
    return
  }
  if (!resp.roomId || !resp.key) return
  closeNoteSocket()
  pending.clear()
  seq = 0
  room = resp.roomId
  key = resp.key
  role = resp.role === 'view' || key.startsWith('ro1.') ? 'view' : 'edit'
  activeRelPath = resp.relPath || activeRelPath
  activeTitle = resp.title || activeRelPath
  crypt = roomCrypto(room, key, role)

  doc = new Y.Doc()
  text = doc.getText('md')
  awareness = presence(doc, scheduleCursor)
  attachDocListener(doc)
  needsRebind = true

  updateFolderActiveHighlight()
  updateFolderBreadcrumb()
  scheduleFolderPresence()
  connect(isFolderMode && editorReady)
}

function applyFolderManifest(cipherPayload) {
  if (!cipherPayload) return
  const plain = folderCrypt.open('folder', cipherPayload)
  const next = JSON.parse(decoder.decode(plain))
  folderManifest = next
  renderFolderTree()
  const files = (next.entries || []).filter((e) => !e.isDir)
  const removed = activeRelPath && !files.some((f) => f.relPath === activeRelPath)
  // Opening a different child replaces the local document and its pending edits.
  if (removed && pending.size) {
    return pause(tr('当前笔记已移出共享文件夹。', 'This note was removed from the shared folder.'), true)
  }
  if (files.length === 0) {
    activeRelPath = pendingRelPath = activeTitle = ''
    closeNoteSocket()
    setEditable?.(false)
    byId('editor').hidden = true
    updateFolderBreadcrumb()
    scheduleFolderPresence()
    connectedStatus()
    return
  }
  updateFolderBreadcrumb()
  if (removed) {
    showHint(
      tr(
        '当前笔记已从文件夹中移除，已切换至其他笔记',
        'This note was removed from the folder. Switched to another note.',
      ),
    )
    activeRelPath = ''
  }
  if (!activeRelPath && !pendingRelPath) {
    openFolderNote(files[0].relPath)
  }
}

function armFolderDeadline() {
  clearTimeout(folderDeadline)
  folderDeadline = setTimeout(
    () => {
      if (!finished) pause(tr('连接超时，正在重新连接。', 'The connection timed out. Reconnecting…'))
    },
    folderOnline ? 26000 : 12000,
  )
}

function receiveFolderFrame(frame) {
  if (frame.type === 'revoked' || frame.type === 'error') return fail(frame.error?.code)
  if (frame.roomId && frame.roomId !== rootRoom) return
  if (!folderOnline) {
    if (frame.type === 'hello_ack') {
      const ack = frame.helloAck
      if (!ack?.accepted || !ack.webEditor || ack.roomId !== rootRoom || ack.negotiatedProtocol !== '1.3')
        return fail('protocol_incompatible')
      folderEpoch = ack.keyEpoch
      folderOnline = true
      retries = 0
      if (ack.encryptedManifest) {
        applyFolderManifest(ack.encryptedManifest)
      } else {
        connectedStatus()
      }
      if (activeRelPath) {
        openFolderNote(activeRelPath)
      }
      scheduleFolderPresence()
    }
    return
  }
  switch (frame.type) {
    case 'folder_manifest':
      applyFolderManifest(frame.cipherPayload)
      break
    case 'folder_ready': {
      if (!frame.cipherPayload) break
      const plain = folderCrypt.open(`fready:${peerId}`, frame.cipherPayload)
      const resp = JSON.parse(decoder.decode(plain))
      if (!pendingRelPath || (resp.relPath && resp.relPath !== pendingRelPath)) break
      pendingRelPath = ''
      switchToChildNote(resp)
      break
    }
    case 'awareness': {
      if (!frame.cipherPayload) break
      const cursor = readPresence(folderCrypt, frame)
      if (!cursor) break
      folderPeerPresence.set(cursor.peerId, { ...cursor, _receivedAt: Date.now() })
      if (cursor.editing) armPresenceDecay()
      updateFolderPresenceDots()
      renderPeerChips()
      break
    }
    case 'peer_left':
      if (frame.peerId && folderPeerPresence.delete(frame.peerId)) {
        updateFolderPresenceDots()
        renderPeerChips()
      }
      break
    case 'role_changed': {
      const nextWritable = frame.roleChanged?.role === 'edit'
      if (writable !== nextWritable) {
        writable = nextWritable
        setEditable?.(writable)
        if (writable) {
          for (const [id, bytes] of pending) sendUpdate(id, bytes)
        } else {
          pending.clear()
        }
        showRoleChange()
        connectedStatus()
        scheduleCursor()
      }
      break
    }
  }
}

function connectFolder() {
  if (!launch || finished || folderSocket) return
  clearTimeout(folderRetry)
  message(tr('连接中…', 'Connecting…'), tr('正在连接共享文件夹…', 'Connecting to the shared folder…'))
  const ws = (folderSocket = new WebSocket(wsURL))
  armFolderDeadline()
  ws.onopen = () => {
    if (folderSocket !== ws) return
    sendFolder('hello', {
      hello: {
        protocolMin: '1.3',
        protocolMax: '1.3',
        clientVersion: 'web',
        roomId: rootRoom,
        peerId,
        guestId: device.guestId,
        guestToken: device.guestToken,
        deviceHint,
        authToken: folderCrypt.authToken,
        requestedRole: initialRole,
      },
    })
  }
  ws.onmessage = (event) => {
    if (folderSocket !== ws) return
    try {
      receiveFolderFrame(JSON.parse(event.data))
      if (folderSocket === ws) armFolderDeadline()
    } catch (error) {
      console.warn('Block could not apply folder message', error.name)
      pause(
        tr(
          '无法同步此文件夹，请重新打开完整邀请链接。',
          'Couldn’t sync this folder. Reopen the full invitation link.',
        ),
        true,
      )
    }
  }
  ws.onclose = (event) => {
    if (folderSocket !== ws) return
    folderSocket = null
    folderOnline = false
    if (event.code === 4101)
      return pause(
        tr(
          '发起人已结束文件夹协同，原链接已失效。',
          'The host stopped sharing this folder. This link no longer works.',
        ),
        true,
      )
    if (event.code === 4102) return fail('host_stopped')
    pause(
      tr('暂时连不上发起人，网络恢复后会自动重试。', 'Can’t reach the host. Block will retry automatically.'),
    )
  }
}

function editorFailed() {
  if (finished) return
  pause(
    tr('编辑器加载失败，请重新打开邀请链接。', 'Couldn’t load the editor. Reopen the invitation link.'),
    true,
  )
  if (!isFolderMode) byId('native').hidden = false
  byId('retry').hidden = false
  byId('retry').onclick = () => location.reload()
}

function initGuestNameControl() {
  const btn = byId('guest-name-btn')
  const label = byId('guest-name-label')
  const dot = byId('guest-name-dot')
  const input = byId('guest-name-input')
  if (!btn || !label || !input) return
  if (dot) dot.style.background = identity.colorHex
  label.textContent = identity.name
  btn.classList.remove('hidden')
  btn.classList.add('inline-flex')

  const openEdit = () => {
    btn.hidden = true
    input.hidden = false
    input.value = device.nickname
    input.focus()
    input.select()
  }
  const commitEdit = (save) => {
    if (input.hidden) return
    if (save) {
      device.saveNickname(input.value)
      label.textContent = identity.name
      scheduleCursor()
    }
    input.hidden = true
    btn.hidden = false
  }
  btn.addEventListener('click', openEdit)
  input.addEventListener('keydown', (e) => {
    if (e.key === 'Enter') {
      e.preventDefault()
      commitEdit(true)
    } else if (e.key === 'Escape') {
      e.preventDefault()
      commitEdit(false)
    }
  })
  input.addEventListener('blur', () => commitEdit(true))
}

function initFolderUI() {
  if (!isFolderMode) return
  const toggle = byId('folder-toggle')
  const closeBtn = byId('folder-close')
  const backdrop = byId('folder-backdrop')
  if (toggle) {
    toggle.hidden = false
    toggle.addEventListener('click', () => {
      folderSidebarOpen = !folderSidebarOpen
      updateFolderSidebarVisibility()
    })
  }
  if (closeBtn) {
    closeBtn.addEventListener('click', () => {
      folderSidebarOpen = false
      updateFolderSidebarVisibility()
    })
  }
  if (backdrop) {
    backdrop.addEventListener('click', () => {
      folderSidebarOpen = false
      updateFolderSidebarVisibility()
    })
  }
  updateFolderSidebarVisibility()
  updateFolderBreadcrumb()
}

function start() {
  byId('title').textContent = rootName
  document.title = `${rootName} - Block`
  initGuestNameControl()
  initFolderUI()
  if (!rootRoom || !rootKey)
    return pause(
      tr(
        '邀请链接不完整，请向发起人索取新链接。',
        'This invitation link is incomplete. Ask the host for a new link.',
      ),
      true,
    )
  if (isFolderMode) {
    folderCrypt = roomCrypto(rootRoom, rootKey, initialRole)
    byId('native').hidden = true
    byId('retry').onclick = connectFolder
  } else {
    crypt = roomCrypto(room, key, role)
    const query = new URLSearchParams({ server: root.href.slice(0, -1), room, name: rootName })
    byId('native').href = `block://collab?${query}#${new URLSearchParams({ key, role })}`
    byId('native').hidden = false
    byId('retry').onclick = connect
  }

  setInterval(() => {
    if (online) {
      send('ping', { sentAtUnixMs: Date.now() })
      scheduleCursor()
    }
    if (isFolderMode && folderOnline) {
      sendFolder('ping', { sentAtUnixMs: Date.now() })
      scheduleFolderPresence()
      updateFolderPresenceDots()
    }
    renderPeerChips()
  }, 10000)

  window.addEventListener('offline', () => {
    if (!finished)
      pause(
        tr(
          '网络已断开，恢复后会自动连接。',
          'You’re offline. Block will reconnect automatically when you’re back online.',
        ),
      )
  })
  window.addEventListener('online', () => {
    if (isFolderMode) connectFolder()
    else connect()
  })
  document.addEventListener('visibilitychange', () => {
    if (document.hidden || finished) return
    if (isFolderMode) {
      if (!folderSocket) connectFolder()
      else if (folderOnline) sendFolder('ping', { sentAtUnixMs: Date.now() })
    } else {
      if (!socket) connect()
      else if (online) send('ping', { sentAtUnixMs: Date.now() })
    }
  })
  window.addEventListener('pageshow', (event) => {
    if (event.persisted) {
      if (isFolderMode) connectFolder()
      else connect()
    }
  })
  window.addEventListener('pagehide', () => {
    if (!finished) {
      pause(tr('协同已暂停。', 'Sharing is paused.'))
      clearTimeout(nextRetry)
      clearTimeout(folderRetry)
    }
  })
  window.addEventListener('beforeunload', (e) => {
    if (pending.size) {
      e.preventDefault()
      e.returnValue = true
    }
  })
  window.addEventListener('hashchange', () => location.reload())
  message(tr('打开中…', 'Opening…'), tr('正在加载 Block 编辑器…', 'Loading the Block editor…'))
  loadEditor().then((run) => {
    launch = run
    if (isFolderMode) connectFolder()
    else connect()
  }, editorFailed)
}
try {
  start()
} catch {
  pause(
    tr(
      '邀请链接无法打开，请向发起人索取新链接。',
      'Couldn’t open this invitation. Ask the host for a new link.',
    ),
    true,
  )
}

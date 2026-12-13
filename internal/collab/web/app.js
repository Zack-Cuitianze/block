import * as Y from 'yjs'
import { baseURL, deriveGuestIdentity, encode, random, roomCrypto } from './crypto.js'
import { editor, loadEditor, presence } from './editor.js'
import { PreviewStore } from './previews.js'

const byId = (id) => document.getElementById(id)
const params = new URLSearchParams(location.hash.slice(1))
const room = params.get('room')
const key = params.get('key')
const role = key?.startsWith('ro1.') || params.get('role') === 'view' ? 'view' : 'edit'
const name = params.get('name') || '协同笔记'
const root = new URL('../', location.href)
const wsURL = new URL('ws', root)
wsURL.protocol = root.protocol === 'https:' ? 'wss:' : 'ws:'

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
  const fallbackName = '访客 ' + guestId.slice(-4).toUpperCase()
  return {
    guestId,
    guestToken,
    nickname: savedNick || fallbackName,
    fallbackName,
    colorHex: savedColor,
    saveNickname(next) {
      const cleaned = String(next || '').trim().slice(0, 24)
      this.nickname = cleaned || this.fallbackName
      try {
        if (cleaned) localStorage.setItem(nickKey, cleaned)
        else localStorage.removeItem(nickKey)
      } catch {
        /* ignore storage restrictions */
      }
      return this.nickname
    },
  }
}

function detectDeviceHint() {
  const ua = navigator.userAgent || ''
  let browser = '浏览器'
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
  name: device.nickname,
  colorHex: device.colorHex,
}
const doc = new Y.Doc()
const text = doc.getText('md')
const peers = new Set()
const pending = new Map()
const decoder = new TextDecoder()
const remote = Symbol('remote')
let socket, crypt, launch, setEditable, nextRetry, cursorTimer, deadline, hintTimer
let editorReady = false
let online = false,
  finished = false,
  writable = false,
  epoch = 0,
  seq = 0,
  retries = 0
const awareness = presence(doc, scheduleCursor)
const previews = new PreviewStore((seq, key) =>
  send('preview_request', { seq, cipherPayload: crypt.seal(`request:${peerId}:${seq}`, epoch, encode(key)) }),
)

function message(status, description = '', retry = false) {
  byId('status').textContent = status
  byId('dot').style.color = online ? 'var(--color-link)' : ''
  byId('notice').hidden = !description
  byId('message').textContent = description
  byId('retry').hidden = !retry
}
function connectedStatus() {
  if (!online) return
  if (!editorReady) return message('打开中…', '正在打开笔记…')
  const count = `${peers.size} 人在线`
  message(!writable ? `只读 · ${count}` : pending.size ? '同步中…' : count)
}
function send(type, fields = {}) {
  if (socket?.readyState === WebSocket.OPEN)
    socket.send(JSON.stringify({ type, roomId: room, peerId, keyEpoch: epoch, ...fields }))
}
function sendUpdate(id, bytes) {
  send('sync_update', { seq: id, cipherPayload: crypt.seal('sync', epoch, bytes) })
}
doc.on('update', (bytes, origin) => {
  if (origin === remote || !writable) return
  pending.set(++seq, bytes)
  if (online) sendUpdate(seq, bytes)
  connectedStatus()
})
function scheduleCursor() {
  if (cursorTimer || !online) return
  cursorTimer = setTimeout(() => {
    cursorTimer = null
    if (!online) return
    const cursor = {
      ...identity,
      role: writable ? 'edit' : 'view',
      ...awareness.cursor(),
      updatedAtMs: Date.now(),
    }
    send('awareness', { cipherPayload: crypt.seal('aware', epoch, encode(JSON.stringify(cursor))) })
  }, 65)
}
function pause(reason, terminal = false) {
  clearTimeout(nextRetry)
  clearTimeout(deadline)
  const old = socket
  socket = null
  old?.close()
  online = false
  finished = terminal
  previews.pause()
  setEditable?.(false)
  peers.clear()
  awareness.remove()
  if (pending.size) reason += ' 有改动尚未同步，请先保留此页面。'
  if (terminal && !pending.size) byId('editor').hidden = true
  if (terminal) byId('native').hidden = true
  message(terminal ? '无法继续协同' : '协同暂停', reason, !terminal)
  if (!terminal) nextRetry = setTimeout(connect, Math.min(15000, 1000 * 2 ** Math.min(retries++, 4)))
}
function showHint(text) {
  const el = byId('hint')
  if (!el) return
  clearTimeout(hintTimer)
  el.textContent = text
  if (text) {
    hintTimer = setTimeout(() => {
      el.textContent = ''
    }, 3200)
  }
}
function fail(code) {
  if (code === 'host_stopped') return pause('发起人暂时离线，恢复后会自动连接。')
  if (code === 'protocol_incompatible') return pause('请让发起人更新 Block 和协同服务。', true)
  if (code === 'read_only_rejected') {
    writable = false
    pending.clear()
    setEditable?.(false)
    showHint('当前为只读权限，无法修改内容')
    connectedStatus()
    return
  }
  if (code === 'guest_denied') return pause('发起人已暂停你的访问权限。', true)
  pause('邀请已失效，请向发起人索取新链接。', true)
}
function apply(payload) {
  Y.applyUpdate(doc, crypt.open('sync', payload), remote)
}
function joined(ack) {
  if (!ack?.accepted || !ack.webEditor || ack.roomId !== room || ack.negotiatedProtocol !== '1.3')
    return fail('protocol_incompatible')
  epoch = ack.keyEpoch
  writable = ack.role === 'edit'
  if (ack.encryptedSnapshot) apply(ack.encryptedSnapshot)
  for (const update of ack.encryptedUpdates ?? []) apply(update)
  for (const id of ack.onlinePeerIds ?? []) peers.add(id)
  peers.add(peerId)
  byId('editor').hidden = false
  setEditable ??= editor(
    text,
    awareness,
    previews,
    launch,
    () => {
      editorReady = true
      connectedStatus()
    },
    editorFailed,
  )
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
      awareness.remove(frame.peerId)
      connectedStatus()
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
      if (changed) {
        showHint(frame.roleChanged?.reason || (writable ? '发起人已允许编辑' : '发起人已切换为只读查看'))
      }
      connectedStatus()
      scheduleCursor()
      break
    }
    case 'awareness': {
      const cursor = JSON.parse(decoder.decode(crypt.open('aware', frame.cipherPayload)))
      if (!cursor.peerId || cursor.peerId === peerId || cursor.peerId !== frame.peerId) break
      if (awareness.receive(cursor)) {
        peers.add(cursor.peerId)
        scheduleCursor()
        connectedStatus()
      }
      break
    }
  }
}
function armDeadline() {
  clearTimeout(deadline)
  deadline = setTimeout(() => pause('连接超时，正在重新连接。'), online ? 26000 : 12000)
}
function connect() {
  if (!launch || finished || socket) return
  clearTimeout(nextRetry)
  message('连接中…', '正在连接发起人的 Block…')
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
      pause('无法同步这篇笔记，请重新打开完整邀请链接。', true)
    }
  }
  ws.onclose = (event) => {
    if (socket !== ws) return
    if (event.code === 4101) return pause('发起人已结束协同，原链接已失效。', true)
    if (event.code === 4102) return fail('host_stopped')
    pause('暂时连不上发起人，网络恢复后会自动重试。')
  }
}

function editorFailed() {
  if (finished) return
  pause('编辑器加载失败，请重新打开邀请链接。', true)
  byId('native').hidden = false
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
    input.value = identity.name === device.fallbackName ? '' : identity.name
    input.focus()
    input.select()
  }
  const commitEdit = (save) => {
    if (input.hidden) return
    if (save) {
      identity.name = device.saveNickname(input.value)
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

function start() {
  byId('title').textContent = name
  document.title = `${name} · Block`
  initGuestNameControl()
  if (!room || !key) return pause('邀请链接不完整，请向发起人索取新链接。', true)
  crypt = roomCrypto(room, key, role)
  const query = new URLSearchParams({ server: root.href.slice(0, -1), room, name })
  byId('native').href = `block://collab?${query}#${new URLSearchParams({ key, role })}`
  byId('native').hidden = false
  byId('retry').onclick = connect
  setInterval(() => {
    if (!online) return
    send('ping', { sentAtUnixMs: Date.now() })
    scheduleCursor()
  }, 10000)
  window.addEventListener('offline', () => {
    if (!finished) pause('网络已断开，恢复后会自动连接。')
  })
  window.addEventListener('online', connect)
  document.addEventListener('visibilitychange', () => {
    if (document.hidden || finished) return
    if (!socket) connect()
    else if (online) send('ping', { sentAtUnixMs: Date.now() })
  })
  window.addEventListener('pageshow', (event) => {
    if (event.persisted) connect()
  })
  window.addEventListener('pagehide', () => {
    if (!finished) {
      pause('协同已暂停。')
      clearTimeout(nextRetry)
    }
  })
  window.addEventListener('beforeunload', (e) => {
    if (pending.size) {
      e.preventDefault()
      e.returnValue = true
    }
  })
  window.addEventListener('hashchange', () => location.reload())
  message('打开中…', '正在加载 Block 编辑器…')
  loadEditor().then((run) => {
    launch = run
    connect()
  }, editorFailed)
}
try {
  start()
} catch {
  pause('邀请链接无法打开，请向发起人索取新链接。', true)
}

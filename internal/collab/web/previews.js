// The native editor caches decoded images and block views. This queue only
// coalesces outstanding transport requests, never persists note contents.
export class PreviewStore {
  constructor(send) {
    this.send = send
  }
  catalog = {}
  online = false
  next = 0
  waiting = new Map()
  queue = []
  inflight = new Map()
  decoding = new Map()
  resume(room, key, role) {
    this.online = true
    try {
      const worker = new Worker('./preview-worker.js')
      this.worker = worker
      worker.onmessage = ({ data }) => {
        if (worker !== this.worker) return
        if (data.id != null) {
          this.decoding.get(data.id)?.(data)
          this.decoding.delete(data.id)
        } else {
          this.accept(data.seq, data.image ? data : data.raw)
        }
      }
      worker.onerror = () => {
        if (this.worker !== worker) return
        this.stopWorker()
        for (const entry of this.waiting.values()) entry.fallback?.()
      }
      worker.postMessage({ room, key, role })
    } catch {
      this.stopWorker()
    }
    this.refreshCatalog(true)
    this.poll = setInterval(() => this.refreshCatalog(false), 20000)
  }
  async refreshCatalog(force) {
    const raw = await this.load('catalog')
    if (!this.online || !raw || raw.length > 256 * 1024) return
    let catalog
    try {
      catalog = JSON.parse(new TextDecoder().decode(raw))
    } catch {
      return
    }
    if (catalog?.languages && (force || JSON.stringify(this.catalog) !== JSON.stringify(catalog))) {
      this.catalog = catalog
      this.changed?.()
    }
  }
  open(seq, kind, payload, crypt) {
    const entry = this.waiting.get(seq)
    if (!entry || entry.fallback) return
    entry.fallback = () => {
      try {
        this.accept(seq, crypt.open(kind, payload))
      } catch {
        this.accept(seq, null)
      }
    }
    if (!this.worker) return entry.fallback()
    this.worker.postMessage({ seq, kind, payload, preview: entry.key !== 'catalog' })
  }
  bitmap(id, bytes, pixels) {
    if (!this.worker) return Promise.resolve({})
    return new Promise((resolve) => {
      this.decoding.set(id, resolve)
      this.worker.postMessage({ id, bytes, pixels }, [bytes.buffer])
    })
  }
  stopWorker() {
    this.worker?.terminate()
    this.worker = null
    for (const done of this.decoding.values()) done({})
    this.decoding.clear()
  }
  pause() {
    this.online = false
    this.catalog = {}
    this.stopWorker()
    clearInterval(this.poll)
    for (const entry of this.inflight.values()) {
      clearTimeout(entry.timer)
      entry.resolve(null)
    }
    this.inflight.clear()
    this.waiting.clear()
    this.queue.length = 0
  }
  load(key) {
    if (!this.online) return Promise.resolve(null)
    const found = this.inflight.get(key)
    if (found) return found.promise
    const entry = { key }
    entry.promise = new Promise((resolve) => {
      entry.resolve = resolve
    })
    this.inflight.set(key, entry)
    this.queue.push(entry)
    queueMicrotask(() => this.pump())
    return entry.promise
  }
  pump() {
    while (this.online && this.waiting.size < 4 && this.queue.length) {
      const entry = this.queue.shift(),
        seq = ++this.next
      this.waiting.set(seq, entry)
      entry.timer = setTimeout(() => this.accept(seq, null), 10000)
      this.send(seq, entry.key)
    }
  }
  accept(seq, payload) {
    const entry = this.waiting.get(seq)
    if (!entry) return
    this.waiting.delete(seq)
    entry.fallback = null
    clearTimeout(entry.timer)
    if (this.online && entry.key !== 'catalog' && !entry.retried && payload?.length === 2) {
      entry.retried = true
      entry.timer = setTimeout(() => {
        this.queue.push(entry)
        this.pump()
      }, 350)
    } else {
      this.inflight.delete(entry.key)
      entry.resolve(payload)
    }
    this.pump()
  }
}

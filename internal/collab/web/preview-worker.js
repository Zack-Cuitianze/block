// The editor and Go's goroutines share the browser UI thread. Keep authenticated
// decryption, base64 unpacking and pixel conversion off that thread.
import { roomCrypto, unbase, encode } from './crypto.js'

let crypt
self.onmessage = async ({ data }) => {
  const { seq, id } = data
  if (data.room) {
    crypt = roomCrypto(data.room, data.key, data.role)
    return
  }
  if (data.bytes) {
    let bitmap
    try {
      // Go has already checked the format, dimensions and pixel budget.
      bitmap = await createImageBitmap(new Blob([data.bytes]))
      const { width, height } = bitmap
      if (width * height !== data.pixels) throw Error('Unexpected image size')
      const canvas = new OffscreenCanvas(width, height)
      const ctx = canvas.getContext('2d', { willReadFrequently: true })
      ctx.drawImage(bitmap, 0, 0)
      const rgba = ctx.getImageData(0, 0, width, height).data
      // MyGo takes premultiplied RGBA, unlike ImageData.
      for (let i = 0; i < rgba.length; i += 4) {
        const alpha = rgba[i + 3]
        if (alpha === 255) continue
        for (let j = i; j < i + 3; j++) rgba[j] = (rgba[j] * alpha) / 255
      }
      self.postMessage({ id, width, height, rgba }, [rgba.buffer])
    } catch {
      self.postMessage({ id })
    } finally {
      bitmap?.close()
    }
    return
  }
  try {
    const raw = crypt.open(data.kind, data.payload)
    if (raw.length > 10 << 20) throw Error('Oversized preview')
    if (data.preview && raw.length > 2) {
      const view = JSON.parse(new TextDecoder().decode(raw))
      if (typeof view.image === 'string' && view.image) {
        const image = unbase(view.image)
        delete view.image
        const meta = encode(JSON.stringify(view))
        self.postMessage({ seq, raw: meta, image, size: raw.length }, [meta.buffer, image.buffer])
        return
      }
    }
    self.postMessage({ seq, raw }, [raw.buffer])
  } catch {
    self.postMessage({ seq, raw: null })
  }
}

// Same byte formats as crypto.go. HTTP LAN origins have getRandomValues but
// usually no SubtleCrypto. No keys, names or note contents go in HTTP requests.
import { gcm } from '@noble/ciphers/aes.js'
import { sha256 } from '@noble/hashes/sha2.js'
import { hmac } from '@noble/hashes/hmac.js'

const utf8 = new TextEncoder()
export const encode = (text) => utf8.encode(text)
export const random = (n) => crypto.getRandomValues(new Uint8Array(n))
export function unbase(text) {
  const normalized = text.replaceAll('-', '+').replaceAll('_', '/')
  if (Uint8Array.fromBase64) return Uint8Array.fromBase64(normalized)
  const binary = atob(normalized)
  const bytes = new Uint8Array(binary.length)
  for (let i = 0; i < binary.length; i++) bytes[i] = binary.charCodeAt(i)
  return bytes
}
export function base(bytes) {
  if (bytes.toBase64) return bytes.toBase64()
  let s = ''
  for (let i = 0; i < bytes.length; i += 16384) s += String.fromCharCode(...bytes.subarray(i, i + 16384))
  return btoa(s)
}
export const baseURL = (bytes) => base(bytes).replaceAll('+', '-').replaceAll('/', '_').replace(/=+$/, '')
const hex = (bytes) => Array.from(bytes, (b) => b.toString(16).padStart(2, '0')).join('')

export function deriveGuestIdentity(deviceSecret) {
  const idHash = sha256(encode(`block-guest-id-v1:${deviceSecret}`))
  const tokHash = sha256(encode(`block-guest-auth-v1:${deviceSecret}`))
  return {
    guestId: `gst-${hex(idHash.subarray(0, 8))}`,
    guestToken: baseURL(tokHash),
  }
}

export function roomCrypto(room, key, role) {
  let aes, token
  if (key.startsWith('ro1.')) {
    const raw = unbase(key.slice(4))
    if (raw.length !== 64) throw Error('invalid key')
    aes = raw.subarray(0, 32)
    token = raw.subarray(32)
  } else {
    const master = sha256(encode(`block-collab-master-v1:${room}:${key}`))
    aes = sha256.create().update(encode('block-collab-e2ee-v1:')).update(master).digest()
    token = hmac(sha256, master, encode(`block-collab-auth-${role}:${room}`))
  }
  function cipher(kind, data) {
    const aad = new Uint8Array([...data.subarray(0, 8), ...encode(`${kind}:${room}`)])
    return gcm(aes, data.subarray(8, 20), aad)
  }
  return {
    authToken: baseURL(token),
    seal(kind, epoch, bytes) {
      const packed = new Uint8Array(36 + bytes.length)
      new DataView(packed.buffer).setBigUint64(0, BigInt(epoch))
      packed.set(random(12), 8)
      packed.set(cipher(kind, packed).encrypt(bytes), 20)
      return base(packed)
    },
    open(kind, payload) {
      const packed = unbase(payload)
      return cipher(kind, packed).decrypt(packed.subarray(20))
    },
  }
}

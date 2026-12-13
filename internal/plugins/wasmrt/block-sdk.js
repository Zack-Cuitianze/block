import * as std from 'qjs:std';

// quickjs-ng compiled for wasm32-wasi has no OS timezone database and always
// reports UTC (getTimezoneOffset() === 0). Patch Date local methods once at
// startup using the host's local UTC offset injected via BLOCK_TZ_OFFSET_SEC.
(function installHostTimezoneShim() {
  const rawOffset = std.getenv('BLOCK_TZ_OFFSET_SEC');
  if (!rawOffset) return;
  const offsetSec = Number.parseInt(rawOffset, 10);
  if (!Number.isFinite(offsetSec) || offsetSec === 0) return;

  const OrigDate = globalThis.Date;
  if (typeof OrigDate !== 'function') return;
  // Never double-shift if a future WASI runtime natively implements local TZ.
  if (new OrigDate(0).getTimezoneOffset() !== 0) return;

  const offsetMs = offsetSec * 1000;
  const offsetMin = -Math.trunc(offsetSec / 60);
  const tzName = std.getenv('BLOCK_TZ_NAME') || '';
  const absOffsetMin = Math.abs(Math.trunc(offsetSec / 60));
  const tzSign = offsetSec >= 0 ? '+' : '-';
  const tzPad2 = (n) => (n < 10 ? '0' + n : '' + n);
  const gmtSuffix = `GMT${tzSign}${tzPad2(Math.floor(absOffsetMin / 60))}${tzPad2(absOffsetMin % 60)}${tzName ? ' (' + tzName + ')' : ''}`;

  const DAYS = ['Sun', 'Mon', 'Tue', 'Wed', 'Thu', 'Fri', 'Sat'];
  const MONTHS = ['Jan', 'Feb', 'Mar', 'Apr', 'May', 'Jun', 'Jul', 'Aug', 'Sep', 'Oct', 'Nov', 'Dec'];

  const proto = OrigDate.prototype;
  const origGetTime = proto.getTime;
  const origSetTime = proto.setTime;
  const origGetUTCFullYear = proto.getUTCFullYear;
  const origGetUTCMonth = proto.getUTCMonth;
  const origGetUTCDate = proto.getUTCDate;
  const origGetUTCDay = proto.getUTCDay;
  const origGetUTCHours = proto.getUTCHours;
  const origGetUTCMinutes = proto.getUTCMinutes;
  const origGetUTCSeconds = proto.getUTCSeconds;
  const origGetUTCMilliseconds = proto.getUTCMilliseconds;
  const origSetUTCFullYear = proto.setUTCFullYear;
  const origSetUTCMonth = proto.setUTCMonth;
  const origSetUTCDate = proto.setUTCDate;
  const origSetUTCHours = proto.setUTCHours;
  const origSetUTCMinutes = proto.setUTCMinutes;
  const origSetUTCSeconds = proto.setUTCSeconds;
  const origSetUTCMilliseconds = proto.setUTCMilliseconds;

  // Single scratch Date reused across single-threaded local component reads.
  const scratch = new OrigDate(0);
  const toLocalScratch = (self) => {
    const t = origGetTime.call(self);
    if (Number.isNaN(t)) return null;
    origSetTime.call(scratch, t + offsetMs);
    return scratch;
  };

  proto.getTimezoneOffset = function getTimezoneOffset() {
    return Number.isNaN(origGetTime.call(this)) ? NaN : offsetMin;
  };
  proto.getFullYear = function getFullYear() {
    const s = toLocalScratch(this);
    return s === null ? NaN : origGetUTCFullYear.call(s);
  };
  proto.getYear = function getYear() {
    const s = toLocalScratch(this);
    return s === null ? NaN : origGetUTCFullYear.call(s) - 1900;
  };
  proto.getMonth = function getMonth() {
    const s = toLocalScratch(this);
    return s === null ? NaN : origGetUTCMonth.call(s);
  };
  proto.getDate = function getDate() {
    const s = toLocalScratch(this);
    return s === null ? NaN : origGetUTCDate.call(s);
  };
  proto.getDay = function getDay() {
    const s = toLocalScratch(this);
    return s === null ? NaN : origGetUTCDay.call(s);
  };
  proto.getHours = function getHours() {
    const s = toLocalScratch(this);
    return s === null ? NaN : origGetUTCHours.call(s);
  };
  proto.getMinutes = function getMinutes() {
    const s = toLocalScratch(this);
    return s === null ? NaN : origGetUTCMinutes.call(s);
  };
  proto.getSeconds = function getSeconds() {
    const s = toLocalScratch(this);
    return s === null ? NaN : origGetUTCSeconds.call(s);
  };
  proto.getMilliseconds = function getMilliseconds() {
    const s = toLocalScratch(this);
    return s === null ? NaN : origGetUTCMilliseconds.call(s);
  };

  const makeLocalSetter = (utcSetter, allowNaNBase) =>
    function localSetter(...args) {
      const t = origGetTime.call(this);
      if (Number.isNaN(t)) {
        if (!allowNaNBase) return NaN;
        origSetTime.call(scratch, 0);
      } else {
        origSetTime.call(scratch, t + offsetMs);
      }
      const next = utcSetter.apply(scratch, args);
      if (Number.isNaN(next)) {
        return origSetTime.call(this, NaN);
      }
      return origSetTime.call(this, next - offsetMs);
    };

  proto.setFullYear = makeLocalSetter(origSetUTCFullYear, true);
  proto.setYear = function setYear(y) {
    const num = Number(y);
    if (Number.isNaN(num)) return origSetTime.call(this, NaN);
    const full = num >= 0 && num <= 99 ? 1900 + Math.trunc(num) : Math.trunc(num);
    return proto.setFullYear.call(this, full);
  };
  proto.setMonth = makeLocalSetter(origSetUTCMonth, false);
  proto.setDate = makeLocalSetter(origSetUTCDate, false);
  proto.setHours = makeLocalSetter(origSetUTCHours, false);
  proto.setMinutes = makeLocalSetter(origSetUTCMinutes, false);
  proto.setSeconds = makeLocalSetter(origSetUTCSeconds, false);
  proto.setMilliseconds = makeLocalSetter(origSetUTCMilliseconds, false);

  const fmtDate = (s) => {
    const y = origGetUTCFullYear.call(s);
    const yStr = y < 0 ? '-' + String(-y).padStart(4, '0') : String(y).padStart(4, '0');
    return `${DAYS[origGetUTCDay.call(s)]} ${MONTHS[origGetUTCMonth.call(s)]} ${tzPad2(origGetUTCDate.call(s))} ${yStr}`;
  };
  const fmtTime = (s) =>
    `${tzPad2(origGetUTCHours.call(s))}:${tzPad2(origGetUTCMinutes.call(s))}:${tzPad2(origGetUTCSeconds.call(s))} ${gmtSuffix}`;

  proto.toDateString = function toDateString() {
    const s = toLocalScratch(this);
    return s === null ? 'Invalid Date' : fmtDate(s);
  };
  proto.toTimeString = function toTimeString() {
    const s = toLocalScratch(this);
    return s === null ? 'Invalid Date' : fmtTime(s);
  };
  proto.toString = function toString() {
    const s = toLocalScratch(this);
    return s === null ? 'Invalid Date' : `${fmtDate(s)} ${fmtTime(s)}`;
  };
  proto.toLocaleDateString = function toLocaleDateString() {
    const s = toLocalScratch(this);
    if (s === null) return 'Invalid Date';
    return `${origGetUTCFullYear.call(s)}/${tzPad2(origGetUTCMonth.call(s) + 1)}/${tzPad2(origGetUTCDate.call(s))}`;
  };
  proto.toLocaleTimeString = function toLocaleTimeString() {
    const s = toLocalScratch(this);
    if (s === null) return 'Invalid Date';
    return `${tzPad2(origGetUTCHours.call(s))}:${tzPad2(origGetUTCMinutes.call(s))}:${tzPad2(origGetUTCSeconds.call(s))}`;
  };
  proto.toLocaleString = function toLocaleString() {
    const s = toLocalScratch(this);
    if (s === null) return 'Invalid Date';
    return `${origGetUTCFullYear.call(s)}/${tzPad2(origGetUTCMonth.call(s) + 1)}/${tzPad2(origGetUTCDate.call(s))} ${tzPad2(origGetUTCHours.call(s))}:${tzPad2(origGetUTCMinutes.call(s))}:${tzPad2(origGetUTCSeconds.call(s))}`;
  };

  // Match ISO date-time strings without an explicit timezone suffix (spec treats
  // YYYY-MM-DDTHH:mm... as local time, whereas date-only YYYY-MM-DD is UTC).
  const LOCAL_ISO_DATETIME_RE = /^\d{4}-\d{2}-\d{2}[T ]\d{2}:\d{2}(?::\d{2}(?:\.\d+)?)?$/;
  const parseLocalAware = (str) => {
    const parsed = OrigDate.parse(str);
    if (!Number.isNaN(parsed) && typeof str === 'string' && LOCAL_ISO_DATETIME_RE.test(str.trim())) {
      return parsed - offsetMs;
    }
    return parsed;
  };

  function PatchedDate(...args) {
    if (!new.target) {
      return new OrigDate().toString();
    }
    if (args.length === 0) {
      return new OrigDate();
    }
    if (args.length === 1) {
      const v = args[0];
      if (typeof v === 'string' && LOCAL_ISO_DATETIME_RE.test(v.trim())) {
        return new OrigDate(parseLocalAware(v));
      }
      return new OrigDate(v);
    }
    const utcMs = OrigDate.UTC(...args);
    return new OrigDate(Number.isNaN(utcMs) ? NaN : utcMs - offsetMs);
  }
  PatchedDate.prototype = proto;
  PatchedDate.now = OrigDate.now;
  PatchedDate.UTC = OrigDate.UTC;
  PatchedDate.parse = parseLocalAware;
  Object.setPrototypeOf(PatchedDate, OrigDate);
  proto.constructor = PatchedDate;
  globalThis.Date = PatchedDate;
})();

let seq = 1000;
const inboundQueue = [];
const activeHostCalls = new Map();

export class HostRPCError extends Error {
  constructor(code, message) {
    super(message);
    this.name = 'HostRPCError';
    this.code = code;
  }
}

export function log(...args) {
  const line = args
    .map((v) => {
      if (typeof v === 'string') return v;
      try {
        return JSON.stringify(v);
      } catch (_err) {
        return String(v);
      }
    })
    .join(' ');
  std.err.puts(line + '\n');
  std.err.flush();
}

export function send(obj) {
  std.out.puts(JSON.stringify(obj) + '\n');
  std.out.flush();
}

export function notifyHost(method, params = {}) {
  send({ jsonrpc: '2.0', method, params: params ?? {} });
}

function readMessageLine() {
  while (true) {
    const line = std.in.getline();
    if (line === null || line === undefined) {
      return null;
    }
    const trimmed = line.trim();
    if (!trimmed) {
      continue;
    }
    try {
      const msg = JSON.parse(trimmed);
      if (msg && typeof msg === 'object' && !Array.isArray(msg)) {
        return msg;
      }
    } catch (_err) {
      // Ignore malformed lines, matching host readLoop behavior.
    }
  }
}

function deliverStreamEvent(state, params) {
  if (!state.onEvent || state.hasErr) {
    return;
  }
  if (state.inCallback) {
    state.pending.push(params);
    return;
  }
  state.inCallback = true;
  try {
    let cur = params;
    while (cur !== undefined) {
      try {
        state.onEvent(cur);
      } catch (err) {
        state.err = err;
        state.hasErr = true;
        state.pending.length = 0;
        break;
      }
      cur = state.pending.shift();
    }
  } finally {
    state.inCallback = false;
  }
}

export function callHost(method, params = {}, onEventOrOptions) {
  let onEvent = null;
  if (typeof onEventOrOptions === 'function') {
    onEvent = onEventOrOptions;
  } else if (onEventOrOptions && typeof onEventOrOptions === 'object') {
    if (typeof onEventOrOptions.onEvent === 'function') {
      onEvent = onEventOrOptions.onEvent;
    } else if (onEventOrOptions.onEvent !== undefined && onEventOrOptions.onEvent !== null) {
      throw new TypeError('callHost options.onEvent must be a function');
    }
  } else if (onEventOrOptions !== undefined && onEventOrOptions !== null) {
    throw new TypeError('callHost third argument must be a function or { onEvent }');
  }

  seq += 1;
  const reqId = `p-${seq}`;
  const callState = {
    onEvent,
    hasErr: false,
    err: null,
    inCallback: false,
    pending: [],
    hasResponse: false,
    response: null,
  };
  activeHostCalls.set(reqId, callState);
  const finishResponse = (msg) => {
    if (msg.error) {
      const code = typeof msg.error.code === 'number' ? msg.error.code : -32000;
      const message = msg.error.message || 'host error';
      throw new HostRPCError(code, message);
    }
    if (callState.hasErr) {
      throw callState.err;
    }
    return msg.result ?? {};
  };
  try {
    send({ jsonrpc: '2.0', id: reqId, method, params: params ?? {} });
    while (true) {
      if (callState.hasResponse) {
        return finishResponse(callState.response);
      }
      const msg = readMessageLine();
      if (msg === null) {
        throw new Error('stdin closed while awaiting host response');
      }
      if (
        msg.method === 'host.stream' &&
        (msg.id === undefined || msg.id === null) &&
        msg.params &&
        typeof msg.params === 'object' &&
        msg.params.request_id !== undefined &&
        msg.params.request_id !== null
      ) {
        const target = activeHostCalls.get(String(msg.params.request_id));
        if (target) {
          deliverStreamEvent(target, msg.params);
          continue;
        }
      }
      const isAnyResponse =
        msg.id !== undefined &&
        msg.id !== null &&
        !msg.method &&
        ('result' in msg || 'error' in msg);
      if (isAnyResponse) {
        const respId = String(msg.id);
        if (respId === reqId) {
          return finishResponse(msg);
        }
        const outer = activeHostCalls.get(respId);
        if (outer) {
          outer.response = msg;
          outer.hasResponse = true;
          continue;
        }
      }
      inboundQueue.push(msg);
    }
  } finally {
    activeHostCalls.delete(reqId);
  }
}

function nextInboundMessage() {
  if (inboundQueue.length > 0) {
    return inboundQueue.shift();
  }
  return readMessageLine();
}

function sendRPCError(reqId, err) {
  if (reqId === undefined || reqId === null) {
    return;
  }
  const message = err && err.message ? String(err.message) : String(err);
  const code = err && typeof err.code === 'number' ? err.code : -32000;
  send({ jsonrpc: '2.0', id: reqId, error: { code, message } });
}

export function serve(handler) {
  if (typeof handler !== 'function') {
    throw new TypeError('serve(handler) requires a function');
  }
  const pump = async () => {
    while (true) {
      const req = nextInboundMessage();
      if (req === null) {
        break;
      }
      const method = req.method;
      if (typeof method !== 'string' || !method) {
        continue;
      }
      const reqId = req.id;
      const params = req.params && typeof req.params === 'object' && !Array.isArray(req.params) ? req.params : {};
      try {
        const raw = handler(method, params, req);
        const result = raw && typeof raw.then === 'function' ? await raw : raw;
        if (reqId !== undefined && reqId !== null) {
          send({ jsonrpc: '2.0', id: reqId, result: result === undefined ? null : result });
        }
      } catch (err) {
        sendRPCError(reqId, err);
      }
      if (method === 'plugin.shutdown') {
        break;
      }
    }
  };
  return pump();
}

export const BlockSDK = {
  HostRPCError,
  log,
  send,
  notifyHost,
  callHost,
  serve,
};

if (typeof globalThis.BlockSDK === 'undefined') globalThis.BlockSDK = BlockSDK;
if (typeof globalThis.HostRPCError === 'undefined') globalThis.HostRPCError = HostRPCError;
if (typeof globalThis.serve === 'undefined') globalThis.serve = serve;
if (typeof globalThis.callHost === 'undefined') globalThis.callHost = callHost;
if (typeof globalThis.notifyHost === 'undefined') globalThis.notifyHost = notifyHost;
if (typeof globalThis.send === 'undefined') globalThis.send = send;
if (typeof globalThis.log === 'undefined') globalThis.log = log;

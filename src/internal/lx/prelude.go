package lx

// prelude installs the LX Music source ABI (globalThis.lx) on top of the
// sandbox. Everything here is plumbing: the source script itself is the only
// user code, and every byte it sends leaves through __lxFetch, which the Go
// side binds to the host proxy.
const prelude = `
(function () {
  'use strict';

  var EVENT_NAMES = { request: 'request', inited: 'inited', updateAlert: 'updateAlert' };
  var handlers = Object.create(null);
  var timers = [];
  var timerID = 0;
  var droppedHeaders = Object.create(null);

  function utf8Bytes(text) {
    var out = [];
    for (var i = 0; i < text.length; i++) {
      var code = text.charCodeAt(i);
      if (code >= 0xd800 && code <= 0xdbff && i + 1 < text.length) {
        var next = text.charCodeAt(i + 1);
        if (next >= 0xdc00 && next <= 0xdfff) {
          code = 0x10000 + ((code - 0xd800) << 10) + (next - 0xdc00);
          i++;
        }
      }
      if (code < 0x80) out.push(code);
      else if (code < 0x800) out.push(0xc0 | (code >> 6), 0x80 | (code & 0x3f));
      else if (code < 0x10000) out.push(0xe0 | (code >> 12), 0x80 | ((code >> 6) & 0x3f), 0x80 | (code & 0x3f));
      else out.push(0xf0 | (code >> 18), 0x80 | ((code >> 12) & 0x3f), 0x80 | ((code >> 6) & 0x3f), 0x80 | (code & 0x3f));
    }
    return out;
  }

  function utf8Text(bytes) {
    var out = '';
    var i = 0;
    while (i < bytes.length) {
      var b = bytes[i++], code, extra;
      if (b < 0x80) code = b;
      else if (b < 0xc0) continue;
      else if (b < 0xe0) { code = b & 0x1f; extra = 1; }
      else if (b < 0xf0) { code = b & 0x0f; extra = 2; }
      else { code = b & 0x07; extra = 3; }
      for (var k = 0; k < extra; k++) code = (code << 6) | (bytes[i++] & 0x3f);
      if (code > 0xffff) {
        code -= 0x10000;
        out += String.fromCharCode(0xd800 + (code >> 10), 0xdc00 + (code & 0x3ff));
      } else {
        out += String.fromCharCode(code);
      }
    }
    return out;
  }

  var B64 = 'ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/';

  function base64Encode(bytes) {
    var out = '';
    for (var i = 0; i < bytes.length; i += 3) {
      var a = bytes[i], b = i + 1 < bytes.length ? bytes[i + 1] : 0, c = i + 2 < bytes.length ? bytes[i + 2] : 0;
      out += B64.charAt(a >> 2);
      out += B64.charAt(((a & 3) << 4) | (b >> 4));
      out += i + 1 < bytes.length ? B64.charAt(((b & 15) << 2) | (c >> 6)) : '=';
      out += i + 2 < bytes.length ? B64.charAt(c & 63) : '=';
    }
    return out;
  }

  function base64Decode(text) {
    var clean = String(text).replace(/[^A-Za-z0-9+/=]/g, '');
    var out = [];
    for (var i = 0; i < clean.length; i += 4) {
      var a = B64.indexOf(clean.charAt(i));
      var b = B64.indexOf(clean.charAt(i + 1));
      if (a < 0 || b < 0) break;
      var c = clean.charAt(i + 2) === '=' ? 0 : B64.indexOf(clean.charAt(i + 2));
      var d = clean.charAt(i + 3) === '=' ? 0 : B64.indexOf(clean.charAt(i + 3));
      out.push(((a << 2) | (b >> 4)) & 0xff);
      if (clean.charAt(i + 2) !== '=') out.push(((b << 4) | (c >> 2)) & 0xff);
      if (clean.charAt(i + 3) !== '=') out.push(((c << 6) | d) & 0xff);
    }
    return out;
  }

  function hexEncode(bytes) {
    var digits = '0123456789abcdef';
    var out = '';
    for (var i = 0; i < bytes.length; i++) out += digits.charAt(bytes[i] >> 4) + digits.charAt(bytes[i] & 15);
    return out;
  }

  function hexDecode(text) {
    var clean = String(text).replace(/[^0-9a-fA-F]/g, '');
    var out = [];
    for (var i = 0; i + 1 < clean.length; i += 2) out.push(parseInt(clean.slice(i, i + 2), 16));
    return out;
  }

  function toBytes(value, encoding) {
    if (value == null) return [];
    if (typeof value === 'number') {
      var zeros = [];
      for (var n = 0; n < value; n++) zeros.push(0);
      return zeros;
    }
    if (typeof value === 'string') {
      var enc = String(encoding || 'utf8').toLowerCase();
      if (enc === 'base64') return base64Decode(value);
      if (enc === 'hex') return hexDecode(value);
      return utf8Bytes(value);
    }
    if (value instanceof ArrayBuffer) return Array.prototype.slice.call(new Uint8Array(value));
    if (ArrayBuffer.isView && ArrayBuffer.isView(value)) {
      return Array.prototype.slice.call(new Uint8Array(value.buffer, value.byteOffset, value.byteLength));
    }
    if (value && value.buffer instanceof ArrayBuffer) return Array.prototype.slice.call(new Uint8Array(value.buffer));
    if (typeof value.length === 'number') return Array.prototype.slice.call(value);
    return [];
  }

  function toArrayBuffer(bytes) {
    return new Uint8Array(bytes).buffer;
  }

  function bufToString(value, encoding) {
    var bytes = toBytes(value);
    var enc = String(encoding || 'utf8').toLowerCase();
    if (enc === 'base64') return base64Encode(bytes);
    if (enc === 'hex') return hexEncode(bytes);
    return utf8Text(bytes);
  }

  function messageOf(error) {
    if (error == null) return '未知错误';
    if (typeof error === 'string') return error;
    if (error.message) return String(error.message);
    return String(error);
  }

  var buffer = {
    from: function (value, encoding) { return toArrayBuffer(toBytes(value, encoding)); },
    bufToString: bufToString
  };

  var crypto = {
    md5: function (value) { return __lxMd5(String(value)); },
    randomBytes: function (size) { return toArrayBuffer(__lxRandom(Number(size) || 0)); },
    aesEncrypt: function (value, mode, key, iv) {
      return toArrayBuffer(__lxAes(toBytes(value), String(mode), toBytes(key), toBytes(iv)));
    },
    rsaEncrypt: function (value, key) {
      return toArrayBuffer(__lxRsa(toBytes(value), String(key)));
    }
  };

  var zlib = {
    inflate: function (value) { return toArrayBuffer(__lxInflate(toBytes(value))); },
    deflate: function (value) { return toArrayBuffer(__lxDeflate(toBytes(value))); }
  };

  var lx = {
    EVENT_NAMES: EVENT_NAMES,
    env: { os: 'mac', version: '2.0.0' },
    utils: { buffer: buffer, crypto: crypto, zlib: zlib },
    request: function (url, options, callback) {
      options = options || {};
      var done = typeof callback === 'function' ? callback : null;
      var clean = {};
      var headers = options.headers || {};
      Object.keys(headers).forEach(function (name) {
        var lower = String(name).toLowerCase();
        if (lower === 'user-agent' || lower === 'accept-encoding' || lower === 'connection' ||
            lower === 'content-length' || lower === 'host') return;
        if (lower === 'accept' || lower === 'content-type' || lower === 'anthropic-version') {
          clean[name] = String(headers[name]);
        } else {
          droppedHeaders[name] = true;
        }
      });
      var body = options.body;
      if (body != null && typeof body !== 'string') body = JSON.stringify(body);
      var run = function (resolve, reject) {
        try {
          var raw = __lxFetch(String(options.method || 'GET').toUpperCase(), String(url),
            body == null ? '' : String(body), JSON.stringify(clean));
          var answer = JSON.parse(raw);
          var response = {
            statusCode: answer.status,
            status: answer.status,
            headers: { 'content-type': answer.contentType || '' },
            body: answer.body,
            url: String(url)
          };
          if (resolve) resolve(response);
          if (done) done(null, response);
        } catch (error) {
          var wrapped = error instanceof Error ? error : new Error(messageOf(error));
          if (reject) reject(wrapped);
          if (done) done(wrapped);
        }
      };
      if (!done) return new Promise(run);
      run(null, null);
    },
    on: function (event, handler) {
      if (typeof handler === 'function') handlers[event] = handler;
    },
    send: function (event, data) {
      if (event === EVENT_NAMES.inited) {
        try { globalThis.__lxInited = JSON.parse(JSON.stringify(data || {})); } catch (error) {
          globalThis.__lxInited = null;
        }
      }
    }
  };

  globalThis.lx = lx;
  globalThis.__lxInited = globalThis.__lxInited || null;
  globalThis.__lxRunTimers = function () {
    var due = timers;
    timers = [];
    for (var i = 0; i < due.length; i++) {
      try { due[i].fn(); } catch (error) {}
    }
    return due.length;
  };
  globalThis.setTimeout = function (fn, ms) {
    var id = ++timerID;
    timers.push({ id: id, fn: fn });
    return id;
  };
  globalThis.clearTimeout = function (id) {
    timers = timers.filter(function (timer) { return timer.id !== id; });
  };
  globalThis.setInterval = function () { return ++timerID; };
  globalThis.clearInterval = function () {};

  globalThis.TextEncoder = function () {
    this.encode = function (value) { return new Uint8Array(utf8Bytes(String(value))); };
  };
  globalThis.TextDecoder = function () {
    this.decode = function (value) { return utf8Text(toBytes(value)); };
  };
  globalThis.console = { log: function () {}, info: function () {}, warn: function () {}, error: function () {}, debug: function () {} };

  globalThis.__lxCall = function (payloadText) {
    try {
      var handler = handlers[EVENT_NAMES.request];
      if (typeof handler !== 'function') {
        return Promise.resolve(JSON.stringify({ ok: false, error: '音源没有注册取址处理器' }));
      }
      var result = handler(JSON.parse(payloadText));
      if (result && typeof result.then === 'function') {
        return Promise.resolve(result).then(function (url) {
          return JSON.stringify({ ok: true, url: url == null ? '' : String(url) });
        }, function (error) {
          return JSON.stringify({ ok: false, error: messageOf(error) });
        });
      }
      return Promise.resolve(JSON.stringify({ ok: true, url: result == null ? '' : String(result) }));
    } catch (error) {
      return Promise.resolve(JSON.stringify({ ok: false, error: messageOf(error) }));
    }
  };

  globalThis.__lxDroppedHeaders = function () {
    var names = Object.keys(droppedHeaders);
    return JSON.stringify(names);
  };
})();
`

// tsbox-js runtime, part 3: URL/URLSearchParams, Blob/File, Headers/Request/Response/FormData (objects only,
// there is no fetch), MessageChannel/MessagePort/MessageEvent. All created lazily on first use.

// ------------------------------------------------------------------ URL (WHATWG URL parser, condensed)
defineLazy(["URL", "URLSearchParams"], () => {
  const specialPorts = { "ftp": 21, "file": null, "http": 80, "https": 443, "ws": 80, "wss": 443 };
  const isSpecial = (scheme) => Object.hasOwn(specialPorts, scheme);
  const C0 = (c) => c < 0x20 || c > 0x7e;
  const FRAG = (c) => C0(c) || c === 0x20 || c === 0x22 || c === 0x3c || c === 0x3e || c === 0x60;
  const QUERY = (c) => C0(c) || c === 0x20 || c === 0x22 || c === 0x23 || c === 0x3c || c === 0x3e;
  const SQUERY = (c) => QUERY(c) || c === 0x27;
  const PATH = (c) => QUERY(c) || c === 0x3f || c === 0x5e || c === 0x60 || c === 0x7b || c === 0x7d;
  const USERINFO = (c) => PATH(c) || c === 0x2f || c === 0x3a || c === 0x3b || c === 0x3d || c === 0x40 || (c >= 0x5b && c <= 0x5d) || c === 0x7c;
  const COMPONENT = (c) => USERINFO(c) || (c >= 0x24 && c <= 0x26) || c === 0x2b || c === 0x2c;
  const FORM = (c) => COMPONENT(c) || c === 0x21 || (c >= 0x27 && c <= 0x29) || c === 0x7e;
  const hex = "0123456789ABCDEF";
  function pctEncode(s, set, spaceAsPlus = false) {
    let out = "";
    for (const ch of s) {
      const c = ch.codePointAt(0);
      if (spaceAsPlus && c === 0x20) out += "+";
      else if (c < 0x80 && !set(c)) out += ch;
      else for (const b of native.utf8Encode(ch)) out += "%" + hex[b >> 4] + hex[b & 15];
    }
    return out;
  }
  const isHex = (c) => (c >= 48 && c <= 57) || (c >= 65 && c <= 70) || (c >= 97 && c <= 102);
  function pctDecodeBytes(s) {
    const b = native.utf8Encode(s);
    const out = new Uint8Array(b.length);
    let n = 0;
    for (let i = 0; i < b.length; i++) {
      if (b[i] === 0x25 && i + 2 < b.length && isHex(b[i + 1]) && isHex(b[i + 2])) {
        out[n++] = parseInt(String.fromCharCode(b[i + 1], b[i + 2]), 16);
        i += 2;
      } else out[n++] = b[i];
    }
    return out.subarray(0, n);
  }
  const pctDecode = (s) => native.utf8Decode(pctDecodeBytes(s), false);

  // ---------------- hosts
  const forbiddenHost = /[\x00\t\n\r #/:<>?@[\\\]^|]/;
  const forbiddenDomain = /[\x00-\x1f\t\n\r #%/:<>?@[\\\]^|\x7f]/;
  function parseIPv4Number(s) {
    if (!s) return NaN;
    let r = 10;
    if (s.length >= 2 && (s.startsWith("0x") || s.startsWith("0X"))) (r = 16), (s = s.slice(2));
    else if (s.length >= 2 && s[0] === "0") (r = 8), (s = s.slice(1));
    if (!s) return 0;
    const re = r === 16 ? /^[0-9a-fA-F]+$/ : r === 8 ? /^[0-7]+$/ : /^[0-9]+$/;
    if (!re.test(s)) return NaN;
    return parseInt(s, r);
  }
  function endsInNumber(host) {
    const parts = host.split(".");
    if (parts[parts.length - 1] === "") {
      if (parts.length === 1) return false;
      parts.pop();
    }
    const last = parts[parts.length - 1];
    if (/^[0-9]+$/.test(last)) return true;
    return !Number.isNaN(parseIPv4Number(last)) && /^0[xX]/.test(last);
  }
  function parseIPv4(host) {
    const parts = host.split(".");
    if (parts[parts.length - 1] === "" && parts.length > 1) parts.pop();
    if (parts.length > 4) return null;
    const nums = parts.map(parseIPv4Number);
    if (nums.some((n) => Number.isNaN(n))) return null;
    for (let i = 0; i < nums.length - 1; i++) if (nums[i] > 255) return null;
    if (nums[nums.length - 1] >= 256 ** (5 - nums.length)) return null;
    let ip = nums[nums.length - 1];
    for (let i = 0; i < nums.length - 1; i++) ip += nums[i] * 256 ** (3 - i);
    return [ip >>> 24, (ip >>> 16) & 255, (ip >>> 8) & 255, ip & 255].join(".");
  }
  function parseIPv6(input) {
    const a = [0, 0, 0, 0, 0, 0, 0, 0];
    let piece = 0, compress = null, p = 0;
    const s = input;
    const cp = (i) => s.charCodeAt(i);
    if (s[p] === ":") {
      if (s[p + 1] !== ":") return null;
      p += 2;
      compress = ++piece;
    }
    while (p < s.length) {
      if (piece === 8) return null;
      if (s[p] === ":") {
        if (compress !== null) return null;
        p++;
        compress = ++piece;
        continue;
      }
      let value = 0, len = 0;
      while (len < 4 && p < s.length && isHex(cp(p))) value = value * 16 + parseInt(s[p], 16), p++, len++;
      if (s[p] === ".") {
        if (len === 0) return null;
        p -= len;
        if (piece > 6) return null;
        let seen = 0;
        while (p < s.length) {
          let v4 = null;
          if (seen > 0) {
            if (s[p] === "." && seen < 4) p++;
            else return null;
          }
          if (!/[0-9]/.test(s[p] ?? "")) return null;
          while (/[0-9]/.test(s[p] ?? "")) {
            const n = +s[p];
            if (v4 === null) v4 = n;
            else if (v4 === 0) return null;
            else v4 = v4 * 10 + n;
            if (v4 > 255) return null;
            p++;
          }
          a[piece] = a[piece] * 256 + v4;
          seen++;
          if (seen === 2 || seen === 4) piece++;
        }
        if (seen !== 4) return null;
        break;
      } else if (s[p] === ":") {
        p++;
        if (p >= s.length) return null;
      } else if (p < s.length) return null;
      a[piece++] = value;
    }
    if (compress !== null) {
      let swaps = piece - compress;
      piece = 7;
      while (piece !== 0 && swaps > 0) {
        [a[piece], a[compress + swaps - 1]] = [a[compress + swaps - 1], a[piece]];
        piece--, swaps--;
      }
    } else if (piece !== 8) return null;
    return a;
  }
  function serializeIPv6(a) {
    let best = -1, bestLen = 1;
    for (let i = 0; i < 8;) {
      if (a[i] !== 0) {
        i++;
        continue;
      }
      let j = i;
      while (j < 8 && a[j] === 0) j++;
      if (j - i > bestLen) (best = i), (bestLen = j - i);
      i = j;
    }
    let out = "";
    let ignore0 = false;
    for (let i = 0; i < 8; i++) {
      if (ignore0 && a[i] === 0) continue;
      ignore0 = false;
      if (best === i) {
        out += i === 0 ? "::" : ":";
        ignore0 = true;
        continue;
      }
      out += a[i].toString(16);
      if (i !== 7) out += ":";
    }
    return out;
  }
  // punycode (RFC 3492) encoder for IDN labels; full UTS #46 mapping is not implemented (lowercasing only)
  function punyEncode(input) {
    const cps = Array.from(input, (c) => c.codePointAt(0));
    let n = 128, delta = 0, bias = 72;
    let out = cps.filter((c) => c < 128).map((c) => String.fromCharCode(c)).join("");
    const b = out.length;
    let h = b;
    if (b) out += "-";
    const digit = (d) => String.fromCharCode(d + 22 + 75 * (d < 26));
    const adapt = (d, num, first) => {
      d = first ? Math.floor(d / 700) : d >> 1;
      d += Math.floor(d / num);
      let k = 0;
      while (d > 455) (d = Math.floor(d / 35)), (k += 36);
      return k + Math.floor((36 * d) / (d + 38));
    };
    while (h < cps.length) {
      const m = Math.min(...cps.filter((c) => c >= n));
      delta += (m - n) * (h + 1);
      n = m;
      for (const c of cps) {
        if (c < n) delta++;
        if (c === n) {
          let q = delta;
          for (let k = 36; ; k += 36) {
            const t = k <= bias ? 1 : k >= bias + 26 ? 26 : k - bias;
            if (q < t) break;
            out += digit(t + ((q - t) % (36 - t)));
            q = Math.floor((q - t) / (36 - t));
          }
          out += digit(q);
          bias = adapt(delta, h + 1, h === b);
          delta = 0;
          h++;
        }
      }
      delta++, n++;
    }
    return out;
  }
  function parseHost(input, special) {
    if (input.startsWith("[")) {
      if (!input.endsWith("]")) return null;
      const a = parseIPv6(input.slice(1, -1));
      return a ? `[${serializeIPv6(a)}]` : null;
    }
    if (!special) {
      if (forbiddenHost.test(input)) return null;
      return pctEncode(input, C0);
    }
    let domain = pctDecode(input);
    domain = domain.normalize("NFC").toLowerCase().replace(/[。．｡]/g, ".");
    if (/[^\x00-\x7f]/.test(domain)) {
      domain = domain.split(".").map((l) => (/[^\x00-\x7f]/.test(l) ? "xn--" + punyEncode(l) : l)).join(".");
    }
    if (!domain || forbiddenDomain.test(domain)) return null;
    if (endsInNumber(domain)) return parseIPv4(domain);
    return domain;
  }

  // ---------------- path helpers
  const isSingleDot = (s) => s === "." || s.toLowerCase() === "%2e";
  const isDoubleDot = (s) => ["..", ".%2e", "%2e.", "%2e%2e"].includes(s.toLowerCase());
  const isWinLetter = (s, normalizedOnly) => /^[A-Za-z]:$/.test(s) || (!normalizedOnly && /^[A-Za-z]\|$/.test(s));
  const startsWithWinLetter = (s) => /^[A-Za-z][:|]([/\\?#]|$)/.test(s);
  function shortenPath(u) {
    if (u.scheme === "file" && u.path.length === 1 && isWinLetter(u.path[0], true)) return;
    u.path.pop();
  }

  // ---------------- the basic URL parser (no state override)
  function parse(input, base) {
    input = input.replace(/^[\x00-\x20]+|[\x00-\x20]+$/g, "").replace(/[\t\n\r]/g, "");
    const u = { scheme: "", username: "", password: "", host: null, port: null, path: [], opaque: false, query: null, fragment: null };
    const cps = Array.from(input);
    let state = "schemeStart";
    let buf = "";
    let atSeen = false, inBrackets = false, passwordSeen = false;
    for (let p = 0; p <= cps.length; p++) {
      const c = cps[p]; // undefined = EOF
      switch (state) {
        case "schemeStart":
          if (c && /[A-Za-z]/.test(c)) {
            buf += c.toLowerCase();
            state = "scheme";
          } else {
            state = "noScheme";
            p--;
          }
          break;
        case "scheme":
          if (c && /[A-Za-z0-9+\-.]/.test(c)) buf += c.toLowerCase();
          else if (c === ":") {
            u.scheme = buf;
            buf = "";
            if (u.scheme === "file") state = "file";
            else if (isSpecial(u.scheme) && base && base.scheme === u.scheme) state = "specialRelativeOrAuthority";
            else if (isSpecial(u.scheme)) state = "specialAuthoritySlashes";
            else if (cps[p + 1] === "/") (state = "pathOrAuthority"), p++;
            else {
              u.opaque = true;
              u.path = "";
              state = "opaquePath";
            }
          } else {
            buf = "";
            state = "noScheme";
            p = -1;
          }
          break;
        case "noScheme":
          if (!base || (base.opaque && c !== "#")) return null;
          if (base.opaque && c === "#") {
            Object.assign(u, { scheme: base.scheme, path: base.path, opaque: true, query: base.query, fragment: "" });
            state = "fragment";
          } else if (base.scheme !== "file") {
            state = "relative";
            p--;
          } else {
            state = "file";
            p--;
          }
          break;
        case "specialRelativeOrAuthority":
          if (c === "/" && cps[p + 1] === "/") {
            state = "specialAuthorityIgnoreSlashes";
            p++;
          } else {
            state = "relative";
            p--;
          }
          break;
        case "pathOrAuthority":
          if (c === "/") state = "authority";
          else {
            state = "path";
            p--;
          }
          break;
        case "relative":
          u.scheme = base.scheme;
          if (c === "/") state = "relativeSlash";
          else if (isSpecial(u.scheme) && c === "\\") state = "relativeSlash";
          else {
            Object.assign(u, { username: base.username, password: base.password, host: base.host, port: base.port, path: [...base.path], query: base.query });
            if (c === "?") {
              u.query = "";
              state = "query";
            } else if (c === "#") {
              u.fragment = "";
              state = "fragment";
            } else if (c !== undefined) {
              u.query = null;
              shortenPath(u);
              state = "path";
              p--;
            }
          }
          break;
        case "relativeSlash":
          if (isSpecial(u.scheme) && (c === "/" || c === "\\")) state = "specialAuthorityIgnoreSlashes";
          else if (c === "/") state = "authority";
          else {
            Object.assign(u, { username: base.username, password: base.password, host: base.host, port: base.port });
            state = "path";
            p--;
          }
          break;
        case "specialAuthoritySlashes":
          if (c === "/" && cps[p + 1] === "/") {
            state = "specialAuthorityIgnoreSlashes";
            p++;
          } else {
            state = "specialAuthorityIgnoreSlashes";
            p--;
          }
          break;
        case "specialAuthorityIgnoreSlashes":
          if (c !== "/" && c !== "\\") {
            state = "authority";
            p--;
          }
          break;
        case "authority":
          if (c === "@") {
            if (atSeen) buf = "%40" + buf;
            atSeen = true;
            for (const ch of buf) {
              if (ch === ":" && !passwordSeen) {
                passwordSeen = true;
                continue;
              }
              const enc = pctEncode(ch, USERINFO);
              if (passwordSeen) u.password += enc;
              else u.username += enc;
            }
            buf = "";
          } else if (c === undefined || c === "/" || c === "?" || c === "#" || (isSpecial(u.scheme) && c === "\\")) {
            if (atSeen && buf === "") return null;
            p -= Array.from(buf).length + 1;
            buf = "";
            state = "host";
          } else buf += c;
          break;
        case "host":
          if (c === ":" && !inBrackets) {
            if (buf === "") return null;
            const h = parseHost(buf, isSpecial(u.scheme));
            if (h === null) return null;
            u.host = h;
            buf = "";
            state = "port";
          } else if (c === undefined || c === "/" || c === "?" || c === "#" || (isSpecial(u.scheme) && c === "\\")) {
            p--;
            if (isSpecial(u.scheme) && buf === "") return null;
            const h = parseHost(buf, isSpecial(u.scheme));
            if (h === null) return null;
            u.host = h;
            buf = "";
            state = "pathStart";
          } else {
            if (c === "[") inBrackets = true;
            if (c === "]") inBrackets = false;
            buf += c;
          }
          break;
        case "port":
          if (c && /[0-9]/.test(c)) buf += c;
          else if (c === undefined || c === "/" || c === "?" || c === "#" || (isSpecial(u.scheme) && c === "\\")) {
            if (buf !== "") {
              const port = parseInt(buf, 10);
              if (port > 65535) return null;
              u.port = specialPorts[u.scheme] === port ? null : port;
              buf = "";
            }
            state = "pathStart";
            p--;
          } else return null;
          break;
        case "file":
          u.scheme = "file";
          u.host = "";
          if (c === "/" || c === "\\") state = "fileSlash";
          else if (base && base.scheme === "file") {
            u.host = base.host;
            u.path = [...base.path];
            u.query = base.query;
            if (c === "?") {
              u.query = "";
              state = "query";
            } else if (c === "#") {
              u.fragment = "";
              state = "fragment";
            } else if (c !== undefined) {
              u.query = null;
              if (!startsWithWinLetter(cps.slice(p).join(""))) shortenPath(u);
              else u.path = [];
              state = "path";
              p--;
            }
          } else {
            state = "path";
            p--;
          }
          break;
        case "fileSlash":
          if (c === "/" || c === "\\") state = "fileHost";
          else {
            if (base && base.scheme === "file") {
              u.host = base.host;
              if (!startsWithWinLetter(cps.slice(p).join("")) && base.path.length && isWinLetter(base.path[0], true)) u.path.push(base.path[0]);
            }
            state = "path";
            p--;
          }
          break;
        case "fileHost":
          if (c === undefined || c === "/" || c === "\\" || c === "?" || c === "#") {
            p--;
            if (isWinLetter(buf, false)) state = "path";
            else if (buf === "") {
              u.host = "";
              state = "pathStart";
            } else {
              let h = parseHost(buf, true);
              if (h === null) return null;
              if (h === "localhost") h = "";
              u.host = h;
              buf = "";
              state = "pathStart";
            }
          } else buf += c;
          break;
        case "pathStart":
          if (isSpecial(u.scheme)) {
            state = "path";
            if (c !== "/" && c !== "\\") p--;
          } else if (c === "?") {
            u.query = "";
            state = "query";
          } else if (c === "#") {
            u.fragment = "";
            state = "fragment";
          } else if (c !== undefined) {
            state = "path";
            if (c !== "/") p--;
          }
          break;
        case "path":
          if (c === undefined || c === "/" || (isSpecial(u.scheme) && c === "\\") || c === "?" || c === "#") {
            const slash = c === "/" || (isSpecial(u.scheme) && c === "\\");
            if (isDoubleDot(buf)) {
              shortenPath(u);
              if (!slash) u.path.push("");
            } else if (isSingleDot(buf) && !slash) u.path.push("");
            else if (!isSingleDot(buf)) {
              if (u.scheme === "file" && u.path.length === 0 && isWinLetter(buf, false)) buf = buf[0] + ":";
              u.path.push(buf);
            }
            buf = "";
            if (c === "?") {
              u.query = "";
              state = "query";
            }
            if (c === "#") {
              u.fragment = "";
              state = "fragment";
            }
          } else buf += pctEncode(c, PATH);
          break;
        case "opaquePath":
          if (c === "?") {
            u.query = "";
            state = "query";
          } else if (c === "#") {
            u.fragment = "";
            state = "fragment";
          } else if (c !== undefined) {
            if (c === " " && (cps[p + 1] === "?" || cps[p + 1] === "#")) u.path += "%20";
            else u.path += pctEncode(c, C0);
          }
          break;
        case "query":
          if (c === "#" || c === undefined) {
            u.query += pctEncode(buf, isSpecial(u.scheme) ? SQUERY : QUERY);
            buf = "";
            if (c === "#") {
              u.fragment = "";
              state = "fragment";
            }
          } else buf += c;
          break;
        case "fragment":
          if (c !== undefined) u.fragment += pctEncode(c, FRAG);
          break;
      }
    }
    if (u.opaque && u.query === null && u.fragment === null) u.path = u.path.replace(/ +$/, "");
    return u;
  }
  const serializePath = (u) => (u.opaque ? u.path : u.path.map((s) => "/" + s).join(""));
  function serialize(u, excludeFragment = false) {
    let out = u.scheme + ":";
    if (u.host !== null) {
      out += "//";
      if (u.username || u.password) out += u.username + (u.password ? ":" + u.password : "") + "@";
      out += u.host;
      if (u.port !== null) out += ":" + u.port;
    } else if (!u.opaque && u.path.length > 1 && u.path[0] === "") out += "/.";
    out += serializePath(u);
    if (u.query !== null) out += "?" + u.query;
    if (!excludeFragment && u.fragment !== null) out += "#" + u.fragment;
    return out;
  }

  // ---------------- URLSearchParams
  function parseForm(s) {
    const out = [];
    for (const part of s.split("&")) {
      if (!part) continue;
      const i = part.indexOf("=");
      const n = i < 0 ? part : part.slice(0, i);
      const v = i < 0 ? "" : part.slice(i + 1);
      out.push([pctDecode(n.replaceAll("+", " ")), pctDecode(v.replaceAll("+", " "))]);
    }
    return out;
  }
  const serializeForm = (list) => list.map(([n, v]) => pctEncode(n, FORM, true) + "=" + pctEncode(v, FORM, true)).join("&");
  const usv = (s) => String(s).toWellFormed();
  let spList, spSetURL, spUpdate;
  class URLSearchParams {
    #list = [];
    #url = null;
    constructor(init = "") {
      if (init instanceof URLSearchParams) this.#list = init.#list.map((x) => [...x]);
      else if (init !== null && typeof init === "object" || typeof init === "function") {
        if (typeof init[Symbol.iterator] === "function") {
          for (const pair of init) {
            const a = [...pair];
            if (a.length !== 2) throw new TypeError("URLSearchParams: each pair must have exactly two items");
            this.#list.push([usv(a[0]), usv(a[1])]);
          }
        } else for (const k of Reflect.ownKeys(init)) {
          const d = Reflect.getOwnPropertyDescriptor(init, k);
          if (d?.enumerable && typeof k === "string") this.#list.push([usv(k), usv(init[k])]);
        }
      } else {
        let s = usv(init);
        if (s.startsWith("?")) s = s.slice(1);
        this.#list = parseForm(s);
      }
    }
    #update() {
      if (!this.#url) return;
      const q = serializeForm(this.#list);
      spUpdate(this.#url, q === "" ? null : q);
    }
    get size() { return this.#list.length; }
    append(n, v) {
      this.#list.push([usv(n), usv(v)]);
      this.#update();
    }
    delete(n, v = undefined) {
      n = usv(n);
      this.#list = this.#list.filter(([k, x]) => !(k === n && (v === undefined || x === usv(v))));
      this.#update();
    }
    get(n) {
      n = usv(n);
      return this.#list.find(([k]) => k === n)?.[1] ?? null;
    }
    getAll(n) {
      n = usv(n);
      return this.#list.filter(([k]) => k === n).map(([, v]) => v);
    }
    has(n, v = undefined) {
      n = usv(n);
      return this.#list.some(([k, x]) => k === n && (v === undefined || x === usv(v)));
    }
    set(n, v) {
      n = usv(n);
      v = usv(v);
      const i = this.#list.findIndex(([k]) => k === n);
      if (i < 0) this.#list.push([n, v]);
      else {
        this.#list[i][1] = v;
        this.#list = this.#list.filter(([k], j) => j <= i || k !== n);
      }
      this.#update();
    }
    sort() {
      const cmp = (a, b) => {
        for (let i = 0; i < Math.min(a.length, b.length); i++) if (a.charCodeAt(i) !== b.charCodeAt(i)) return a.charCodeAt(i) - b.charCodeAt(i);
        return a.length - b.length;
      };
      this.#list = this.#list.map((x, i) => [x, i]).sort((a, b) => cmp(a[0][0], b[0][0]) || a[1] - b[1]).map((x) => x[0]);
      this.#update();
    }
    forEach(fn, thisArg = undefined) {
      for (let i = 0; i < this.#list.length; i++) fn.call(thisArg, this.#list[i][1], this.#list[i][0], this);
    }
    *entries() {
      for (let i = 0; i < this.#list.length; i++) yield [this.#list[i][0], this.#list[i][1]];
    }
    *keys() {
      for (const [k] of this.entries()) yield k;
    }
    *values() {
      for (const [, v] of this.entries()) yield v;
    }
    [Symbol.iterator]() { return this.entries(); }
    toString() { return serializeForm(this.#list); }
    static {
      spList = (sp, list) => { sp.#list = list; };
      spSetURL = (sp, url) => { sp.#url = url; };
    }
  }
  ObjectDefineProperty(URLSearchParams.prototype, Symbol.toStringTag, { value: "URLSearchParams", configurable: true });

  // ---------------- URL
  class URL {
    #u;
    #sp;
    constructor(url, base = undefined) {
      let b = null;
      if (base !== undefined) {
        b = parse(usv(base), null);
        if (!b) throw new TypeError(`Invalid base URL: ${base}`);
      }
      const u = parse(usv(url), b);
      if (!u) throw new TypeError(`Invalid URL: ${url}`);
      this.#u = u;
      this.#sp = new URLSearchParams(u.query ?? "");
      spSetURL(this.#sp, this);
    }
    static canParse(url, base = undefined) {
      try {
        new URL(url, base);
        return true;
      } catch {
        return false;
      }
    }
    static parse(url, base = undefined) {
      try {
        return new URL(url, base);
      } catch {
        return null;
      }
    }
    static {
      spUpdate = (url, q) => { url.#u.query = q; };
    }
    #syncParams() {
      spList(this.#sp, parseForm(this.#u.query ?? ""));
    }
    get href() { return serialize(this.#u); }
    set href(v) {
      const u = parse(usv(v), null);
      if (!u) throw new TypeError(`Invalid URL: ${v}`);
      this.#u = u;
      this.#syncParams();
    }
    get origin() {
      const u = this.#u;
      if (u.scheme === "blob") {
        try {
          return new URL(serializePath(u)).origin;
        } catch {
          return "null";
        }
      }
      if (!isSpecial(u.scheme) || u.scheme === "file") return "null";
      return `${u.scheme}://${u.host}${u.port !== null ? ":" + u.port : ""}`;
    }
    get protocol() { return this.#u.scheme + ":"; }
    set protocol(v) {
      const m = /^([A-Za-z][A-Za-z0-9+\-.]*)/.exec(usv(v));
      if (!m) return;
      const scheme = m[1].toLowerCase();
      const u = this.#u;
      if (isSpecial(u.scheme) !== isSpecial(scheme)) return;
      if (scheme === "file" && (u.username || u.password || u.port !== null)) return;
      if (u.scheme === "file" && u.host === "") return;
      u.scheme = scheme;
      if (u.port === specialPorts[scheme]) u.port = null;
    }
    get username() { return this.#u.username; }
    set username(v) {
      const u = this.#u;
      if (u.host === null || u.host === "" || u.scheme === "file") return;
      u.username = pctEncode(usv(v), USERINFO);
    }
    get password() { return this.#u.password; }
    set password(v) {
      const u = this.#u;
      if (u.host === null || u.host === "" || u.scheme === "file") return;
      u.password = pctEncode(usv(v), USERINFO);
    }
    get host() {
      const u = this.#u;
      return u.host === null ? "" : u.host + (u.port !== null ? ":" + u.port : "");
    }
    set host(v) {
      const u = this.#u;
      if (u.opaque) return;
      const t = parse(`${u.scheme}://${usv(v).split(/[/?#\\]/)[0]}`, null);
      if (!t || t.host === null || (isSpecial(u.scheme) && t.host === "")) return;
      u.host = t.host;
      if (/:\d/.test(usv(v).replace(/^\[.*\]/, ""))) u.port = t.port;
    }
    get hostname() { return this.#u.host ?? ""; }
    set hostname(v) {
      const u = this.#u;
      if (u.opaque) return;
      const t = parse(`${u.scheme}://${usv(v).split(/[/?#\\]/)[0].replace(/:.*$/, "")}`, null);
      if (!t || t.host === null || (isSpecial(u.scheme) && t.host === "")) return;
      u.host = t.host;
    }
    get port() { return this.#u.port === null ? "" : String(this.#u.port); }
    set port(v) {
      const u = this.#u;
      if (u.host === null || u.host === "" || u.scheme === "file") return;
      v = usv(v);
      if (v === "") {
        u.port = null;
        return;
      }
      const m = /^[0-9]+/.exec(v);
      if (!m) return;
      const n = parseInt(m[0], 10);
      if (n > 65535) return;
      u.port = specialPorts[u.scheme] === n ? null : n;
    }
    get pathname() { return serializePath(this.#u); }
    set pathname(v) {
      const u = this.#u;
      if (u.opaque) return;
      const host = u.host === null ? "" : u.host;
      const t = parse(`${u.scheme}://${isSpecial(u.scheme) ? host || "h" : host}/${usv(v).replace(/^[/\\]/, "")}`, null);
      if (!t) return;
      u.path = t.path;
    }
    get search() { return !this.#u.query ? "" : "?" + this.#u.query; }
    set search(v) {
      v = usv(v);
      if (v === "") {
        this.#u.query = null;
        spList(this.#sp, []);
        return;
      }
      if (v.startsWith("?")) v = v.slice(1);
      this.#u.query = pctEncode(v, isSpecial(this.#u.scheme) ? SQUERY : QUERY);
      this.#syncParams();
    }
    get searchParams() { return this.#sp; }
    get hash() { return !this.#u.fragment ? "" : "#" + this.#u.fragment; }
    set hash(v) {
      v = usv(v);
      if (v === "") {
        this.#u.fragment = null;
        return;
      }
      if (v.startsWith("#")) v = v.slice(1);
      this.#u.fragment = pctEncode(v, FRAG);
    }
    toString() { return this.href; }
    toJSON() { return this.href; }
  }
  ObjectDefineProperty(URL.prototype, Symbol.toStringTag, { value: "URL", configurable: true });
  return { URL, URLSearchParams };
});

// ------------------------------------------------------------------ Blob / File
let blobBytes; // Blob -> Uint8Array (internal)
defineLazy(["Blob", "File"], () => {
  const normType = (t) => (t === undefined ? "" : /^[\x20-\x7e]*$/.test(String(t)) ? String(t).toLowerCase() : "");
  class Blob {
    #bytes;
    #type;
    constructor(parts = [], options = undefined) {
      const chunks = [];
      let n = 0;
      const enc = new TextEncoder();
      for (const p of parts) {
        let b;
        if (p instanceof Blob) b = p.#bytes;
        else if (p instanceof ArrayBuffer) b = new Uint8Array(p.slice(0));
        else if (ArrayBuffer.isView(p)) b = new Uint8Array(p.buffer.slice(p.byteOffset, p.byteOffset + p.byteLength));
        else {
          let s = String(p);
          if (options?.endings === "native") s = s.replace(/\r?\n/g, "\n");
          b = enc.encode(s);
        }
        chunks.push(b);
        n += b.length;
      }
      const all = new Uint8Array(n);
      let o = 0;
      for (const c of chunks) all.set(c, o), (o += c.length);
      this.#bytes = all;
      this.#type = normType(options?.type);
    }
    get size() { return this.#bytes.length; }
    get type() { return this.#type; }
    slice(start = 0, end = undefined, type = undefined) {
      const len = this.#bytes.length;
      const rel = (x, d) => (x === undefined ? d : x < 0 ? Math.max(len + x, 0) : Math.min(x, len));
      const s = rel(start, 0), e = rel(end, len);
      const b = new Blob([], { type });
      b.#bytes = this.#bytes.slice(s, Math.max(s, e));
      return b;
    }
    async text() { return new TextDecoder().decode(this.#bytes); }
    async arrayBuffer() { return this.#bytes.slice().buffer; }
    async bytes() { return this.#bytes.slice(); }
    stream() {
      const b = this.#bytes;
      let off = 0;
      return new ReadableStream({
        type: "bytes",
        pull(c) {
          if (off >= b.length) return c.close();
          const n = Math.min(65536, b.length - off);
          c.enqueue(b.slice(off, off + n));
          off += n;
        },
      });
    }
    static {
      blobBytes = (b) => b.#bytes;
    }
  }
  ObjectDefineProperty(Blob.prototype, Symbol.toStringTag, { value: "Blob", configurable: true });
  class File extends Blob {
    #name;
    #lm;
    constructor(parts, name, options = undefined) {
      if (arguments.length < 2) throw new TypeError("File: name is required");
      super(parts, options);
      this.#name = String(name);
      this.#lm = options?.lastModified === undefined ? Date.now() : Number(options.lastModified);
    }
    get name() { return this.#name; }
    get lastModified() { return this.#lm; }
  }
  ObjectDefineProperty(File.prototype, Symbol.toStringTag, { value: "File", configurable: true });
  cloneHook = (v) => {
    if (v instanceof File) return new File([v], v.name, { type: v.type, lastModified: v.lastModified });
    if (v instanceof Blob) return new Blob([v], { type: v.type });
    return undefined;
  };
  return { Blob, File };
});

// ------------------------------------------------------------------ Headers / Request / Response / FormData
defineLazy(["Headers", "Request", "Response", "FormData"], () => {
  const tokenRe = /^[!#$%&'*+\-.^_`|~0-9A-Za-z]+$/;
  const normValue = (v) => String(v).replace(/^[\t\n\r ]+|[\t\n\r ]+$/g, "");
  const checkName = (n) => {
    n = String(n);
    if (!tokenRe.test(n)) throw new TypeError(`Invalid header name: "${n}"`);
    return n.toLowerCase();
  };
  const checkValue = (v) => {
    v = normValue(v);
    if (/[\0\r\n]/.test(v)) throw new TypeError("Invalid header value");
    return v;
  };
  class Headers {
    #m = new Map(); // lower name -> [values]
    #guard = "none";
    constructor(init = undefined) {
      if (init === undefined || init === null) return;
      if (init instanceof Headers) for (const [k, v] of init.#m) this.#m.set(k, [...v]);
      else if (typeof init[Symbol.iterator] === "function") {
        for (const pair of init) {
          const a = [...pair];
          if (a.length !== 2) throw new TypeError("Headers: each pair must have two items");
          this.append(a[0], a[1]);
        }
      } else for (const k of Object.keys(init)) this.append(k, init[k]);
    }
    #check() {
      if (this.#guard === "immutable") throw new TypeError("Headers are immutable");
    }
    append(n, v) {
      this.#check();
      n = checkName(n);
      v = checkValue(v);
      const l = this.#m.get(n);
      if (l) l.push(v);
      else this.#m.set(n, [v]);
    }
    delete(n) {
      this.#check();
      this.#m.delete(checkName(n));
    }
    get(n) {
      const l = this.#m.get(checkName(n));
      return l ? l.join(", ") : null;
    }
    getSetCookie() { return [...(this.#m.get("set-cookie") ?? [])]; }
    has(n) { return this.#m.has(checkName(n)); }
    set(n, v) {
      this.#check();
      this.#m.set(checkName(n), [checkValue(v)]);
    }
    forEach(fn, thisArg = undefined) {
      for (const [k, v] of this) fn.call(thisArg, v, k, this);
    }
    *entries() {
      for (const k of [...this.#m.keys()].sort()) {
        if (k === "set-cookie") for (const v of this.#m.get(k)) yield [k, v];
        else yield [k, this.#m.get(k).join(", ")];
      }
    }
    *keys() {
      for (const [k] of this.entries()) yield k;
    }
    *values() {
      for (const [, v] of this.entries()) yield v;
    }
    [Symbol.iterator]() { return this.entries(); }
    static {
      Headers.freeze = (h) => { h.#guard = "immutable"; return h; };
    }
  }
  ObjectDefineProperty(Headers.prototype, Symbol.toStringTag, { value: "Headers", configurable: true });

  class FormData {
    #l = [];
    constructor(form = undefined) {
      if (form !== undefined) throw new TypeError("FormData: there are no HTML forms in tsbox-js");
    }
    #entry(n, v, filename) {
      n = String(n);
      if (v instanceof Blob) {
        if (!(v instanceof File) || filename !== undefined) v = new File([v], filename ?? (v instanceof File ? v.name : "blob"), { type: v.type });
        return [n, v];
      }
      return [n, String(v)];
    }
    append(n, v, filename = undefined) { this.#l.push(this.#entry(n, v, filename)); }
    delete(n) { this.#l = this.#l.filter(([k]) => k !== String(n)); }
    get(n) { return this.#l.find(([k]) => k === String(n))?.[1] ?? null; }
    getAll(n) { return this.#l.filter(([k]) => k === String(n)).map(([, v]) => v); }
    has(n) { return this.#l.some(([k]) => k === String(n)); }
    set(n, v, filename = undefined) {
      const e = this.#entry(n, v, filename);
      const i = this.#l.findIndex(([k]) => k === e[0]);
      if (i < 0) this.#l.push(e);
      else this.#l = [...this.#l.slice(0, i), e, ...this.#l.slice(i + 1).filter(([k]) => k !== e[0])];
    }
    forEach(fn, thisArg = undefined) {
      for (const [k, v] of this.#l) fn.call(thisArg, v, k, this);
    }
    *entries() {
      for (let i = 0; i < this.#l.length; i++) yield [...this.#l[i]];
    }
    *keys() {
      for (const [k] of this.entries()) yield k;
    }
    *values() {
      for (const [, v] of this.entries()) yield v;
    }
    [Symbol.iterator]() { return this.entries(); }
  }
  ObjectDefineProperty(FormData.prototype, Symbol.toStringTag, { value: "FormData", configurable: true });

  const enc = new TextEncoder();
  function encodeMultipart(fd) {
    const boundary = "----tsboxFormBoundary" + crypto.randomUUID().replaceAll("-", "");
    const esc = (s) => s.replace(/\r?\n|\r/g, "\r\n").replaceAll("\"", "%22");
    const parts = [];
    for (const [k, v] of fd) {
      if (typeof v === "string") parts.push(`--${boundary}\r\nContent-Disposition: form-data; name="${esc(k)}"\r\n\r\n${v.replace(/\r?\n|\r/g, "\r\n")}\r\n`);
      else {
        parts.push(`--${boundary}\r\nContent-Disposition: form-data; name="${esc(k)}"; filename="${esc(v.name)}"\r\nContent-Type: ${v.type || "application/octet-stream"}\r\n\r\n`);
        parts.push(v, "\r\n");
      }
    }
    parts.push(`--${boundary}--\r\n`);
    return [new Blob(parts), `multipart/form-data; boundary=${boundary}`];
  }
  // body -> { bytes | stream, type }
  function extractBody(body) {
    if (body === null || body === undefined) return { bytes: null, stream: null, type: null };
    if (body instanceof ReadableStream) return { bytes: null, stream: body, type: null };
    if (body instanceof Blob) return { bytes: blobBytes(body).slice(), stream: null, type: body.type || null };
    if (body instanceof ArrayBuffer) return { bytes: new Uint8Array(body.slice(0)), stream: null, type: null };
    if (ArrayBuffer.isView(body)) return { bytes: new Uint8Array(body.buffer.slice(body.byteOffset, body.byteOffset + body.byteLength)), stream: null, type: null };
    if (body instanceof URLSearchParams) return { bytes: enc.encode(body.toString()), stream: null, type: "application/x-www-form-urlencoded;charset=UTF-8" };
    if (body instanceof FormData) {
      const [b, t] = encodeMultipart(body);
      return { bytes: blobBytes(b), stream: null, type: t };
    }
    return { bytes: enc.encode(String(body)), stream: null, type: "text/plain;charset=UTF-8" };
  }
  async function readAll(stream) {
    const chunks = [];
    let n = 0;
    for await (const c of stream) {
      const u = typeof c === "string" ? enc.encode(c) : toU8(c, "body chunk");
      chunks.push(u);
      n += u.length;
    }
    const out = new Uint8Array(n);
    let o = 0;
    for (const c of chunks) out.set(c, o), (o += c.length);
    return out;
  }
  const BODY = new WeakMap(); // Request|Response -> { bytes, stream, used }
  class BodyMixin {
    get body() {
      const b = BODY.get(this);
      if (!b.stream && b.bytes) {
        const bytes = b.bytes;
        b.stream = new ReadableStream({ type: "bytes", start(c) { if (bytes.length) c.enqueue(bytes.slice()); c.close(); } });
      }
      return b.stream;
    }
    get bodyUsed() {
      const b = BODY.get(this);
      return b.used || (b.stream ? b.stream.locked && b.consumed === true : false);
    }
    async #consume() {
      const b = BODY.get(this);
      if (b.used) throw new TypeError("Body already consumed");
      b.used = true;
      if (b.stream) return readAll(b.stream);
      return b.bytes ? b.bytes.slice() : new Uint8Array(0);
    }
    async arrayBuffer() { return (await this.#consume()).buffer; }
    async bytes() { return await this.#consume(); }
    async text() { return new TextDecoder().decode(await this.#consume()); }
    async json() { return JSON.parse(await this.text()); }
    async blob() { return new Blob([await this.#consume()], { type: this.headers.get("content-type") ?? "" }); }
    async formData() {
      const ct = this.headers.get("content-type") ?? "";
      if (ct.startsWith("application/x-www-form-urlencoded")) {
        const fd = new FormData();
        for (const [k, v] of new URLSearchParams(await this.text())) fd.append(k, v);
        return fd;
      }
      throw new TypeError("formData(): only application/x-www-form-urlencoded is supported by tsbox-js");
    }
  }
  const methods = ["DELETE", "GET", "HEAD", "OPTIONS", "POST", "PUT", "PATCH"];
  class Request extends BodyMixin {
    #i;
    constructor(input, init = undefined) {
      super();
      let base = {};
      if (input instanceof Request) {
        base = { ...input.#i, headers: new Headers(input.#i.headers) };
        const ob = BODY.get(input);
        BODY.set(this, { bytes: ob.bytes, stream: ob.stream, used: false });
      } else {
        base = { url: new URL(String(input)).href, method: "GET", headers: new Headers(), signal: new AbortController().signal, redirect: "follow" };
        BODY.set(this, { bytes: null, stream: null, used: false });
      }
      let method = init?.method !== undefined ? String(init.method) : base.method;
      if (methods.includes(method.toUpperCase())) method = method.toUpperCase();
      if (!tokenRe.test(method)) throw new TypeError(`Invalid method: ${method}`);
      const headers = init?.headers !== undefined ? new Headers(init.headers) : base.headers;
      this.#i = { url: base.url, method, headers, signal: init?.signal ?? base.signal, redirect: init?.redirect ?? base.redirect,
        cache: init?.cache ?? "default", credentials: init?.credentials ?? "same-origin", mode: init?.mode ?? "cors",
        referrer: init?.referrer ?? "about:client", integrity: init?.integrity ?? "", keepalive: !!init?.keepalive };
      if (init?.body !== undefined && init.body !== null) {
        if (method === "GET" || method === "HEAD") throw new TypeError("Request with GET/HEAD method cannot have body.");
        const b = extractBody(init.body);
        BODY.set(this, { bytes: b.bytes, stream: b.stream, used: false });
        if (b.type && !headers.has("content-type")) headers.set("content-type", b.type);
      }
    }
    get url() { return this.#i.url; }
    get method() { return this.#i.method; }
    get headers() { return this.#i.headers; }
    get signal() { return this.#i.signal; }
    get redirect() { return this.#i.redirect; }
    get cache() { return this.#i.cache; }
    get credentials() { return this.#i.credentials; }
    get mode() { return this.#i.mode; }
    get referrer() { return this.#i.referrer; }
    get integrity() { return this.#i.integrity; }
    get keepalive() { return this.#i.keepalive; }
    get destination() { return ""; }
    clone() {
      const b = BODY.get(this);
      if (b.used) throw new TypeError("Body already consumed");
      if (b.stream) {
        const [a, c] = b.stream.tee();
        b.stream = a;
        const r = new Request(this);
        BODY.get(r).stream = c;
        return r;
      }
      return new Request(this);
    }
  }
  ObjectDefineProperty(Request.prototype, Symbol.toStringTag, { value: "Request", configurable: true });
  class Response extends BodyMixin {
    #i;
    constructor(body = null, init = undefined) {
      super();
      const status = init?.status === undefined ? 200 : Number(init.status);
      if (!Number.isInteger(status) || status < 200 || status > 599) throw new RangeError(`Invalid status: ${init?.status}`);
      const statusText = init?.statusText === undefined ? "" : String(init.statusText);
      const headers = new Headers(init?.headers);
      const b = extractBody(body);
      if (b.bytes !== null || b.stream !== null) {
        if ([101, 103, 204, 205, 304].includes(status)) throw new TypeError("Response with null body status cannot have body");
        if (b.type && !headers.has("content-type")) headers.set("content-type", b.type);
      }
      BODY.set(this, { bytes: b.bytes, stream: b.stream, used: false });
      this.#i = { status, statusText, headers, type: "default", url: "", redirected: false };
    }
    get status() { return this.#i.status; }
    get ok() { return this.#i.status >= 200 && this.#i.status < 300; }
    get statusText() { return this.#i.statusText; }
    get headers() { return this.#i.headers; }
    get type() { return this.#i.type; }
    get url() { return this.#i.url; }
    get redirected() { return this.#i.redirected; }
    clone() {
      const b = BODY.get(this);
      if (b.used) throw new TypeError("Body already consumed");
      const r = new Response(null, { status: this.status === 0 ? 200 : this.status, statusText: this.statusText, headers: this.headers });
      r.#i.type = this.#i.type;
      r.#i.status = this.#i.status;
      if (b.stream) {
        const [a, c] = b.stream.tee();
        b.stream = a;
        BODY.set(r, { bytes: null, stream: c, used: false });
      } else BODY.set(r, { bytes: b.bytes, stream: null, used: false });
      return r;
    }
    static error() {
      const r = new Response(null);
      r.#i.status = 0;
      r.#i.type = "error";
      Headers.freeze(r.#i.headers);
      return r;
    }
    static json(data, init = undefined) {
      const s = JSON.stringify(data);
      if (s === undefined) throw new TypeError("Response.json: data is not JSON serializable");
      const headers = new Headers(init?.headers);
      if (!headers.has("content-type")) headers.set("content-type", "application/json");
      return new Response(s, { ...init, headers });
    }
    static redirect(url, status = 302) {
      if (![301, 302, 303, 307, 308].includes(status)) throw new RangeError("Invalid redirect status");
      const r = new Response(null, { status, headers: { location: new URL(String(url)).href } });
      Headers.freeze(r.#i.headers);
      return r;
    }
  }
  ObjectDefineProperty(Response.prototype, Symbol.toStringTag, { value: "Response", configurable: true });
  return { Headers, Request, Response, FormData };
});

// ------------------------------------------------------------------ MessageChannel / MessagePort / MessageEvent
defineLazy(["MessageChannel", "MessagePort", "MessageEvent"], () => {
  class MessageEvent extends Event {
    #i;
    constructor(type, init = undefined) {
      super(type, init);
      this.#i = { data: init?.data, origin: String(init?.origin ?? ""), lastEventId: String(init?.lastEventId ?? ""), source: init?.source ?? null, ports: ObjectFreeze([...(init?.ports ?? [])]) };
    }
    get data() { return this.#i.data; }
    get origin() { return this.#i.origin; }
    get lastEventId() { return this.#i.lastEventId; }
    get source() { return this.#i.source; }
    get ports() { return this.#i.ports; }
  }
  const portKey = {};
  let entangle, deliverTo;
  class MessagePort extends EventTarget {
    #other = null;
    #queue = [];
    #started = false;
    #closed = false;
    #scheduled = false;
    constructor(key) {
      if (key !== portKey) throw new TypeError("Illegal constructor");
      super();
    }
    postMessage(message, transfer = undefined) {
      if (this.#closed) return;
      const opts = Array.isArray(transfer) ? { transfer } : transfer;
      const data = structuredClone(message, opts);
      if (this.#other) deliverTo(this.#other, data);
    }
    start() {
      this.#started = true;
      this.#flush();
    }
    close() {
      this.#closed = true;
      if (this.#other) {
        const o = this.#other;
        this.#other = null;
        entangle(o, null);
      }
    }
    #flush() {
      if (!this.#started || this.#scheduled || !this.#queue.length) return;
      this.#scheduled = true;
      setTimeout(() => {
        this.#scheduled = false;
        while (this.#queue.length && this.#started && !this.#closed) {
          this.dispatchEvent(new MessageEvent("message", { data: this.#queue.shift() }));
        }
      }, 0);
    }
    static {
      entangle = (a, b) => { a.#other = b; };
      deliverTo = (p, data) => {
        if (p.#closed) return;
        p.#queue.push(data);
        p.#flush();
      };
    }
  }
  defineEventHandler(MessagePort.prototype, "message", (port) => port.start());
  defineEventHandler(MessagePort.prototype, "messageerror");
  class MessageChannel {
    #p1 = new MessagePort(portKey);
    #p2 = new MessagePort(portKey);
    constructor() {
      entangle(this.#p1, this.#p2);
      entangle(this.#p2, this.#p1);
    }
    get port1() { return this.#p1; }
    get port2() { return this.#p2; }
  }
  return { MessageChannel, MessagePort, MessageEvent };
});

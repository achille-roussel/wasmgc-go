// Host glue for wasmgc-go modules (browser). See docs/design/07-host-and-js.md.
//
// Instantiates a module, supplies the imports the module declares, wraps
// suspending imports in WebAssembly.Suspending, and always calls exports
// under WebAssembly.promising. JSPI is required; there is no opt-out.
//
// Park / ready / spawn implement the JSPI scheduler in docs/design/04:
// spawn is a macrotask (setTimeout 0) calling promising(_sched); the main
// export's promise reaction exits as a microtask, so a returning main does
// not run queued goroutines, while a parked main does.
//
// Node/CLI host code lives in lib/wasmgc.js (imports this module).

function requireJSPI() {
  if (
    typeof WebAssembly.Suspending !== "function" ||
    typeof WebAssembly.promising !== "function"
  ) {
    throw new Error(
      `wasmgc.js: JSPI required (WebAssembly.Suspending / promising). ` +
        `Need a host with JSPI (Chrome/Edge 137+, Firefox 153+, Safari 27+, Node.js 25+). See docs/design/07-host-and-js.md.`,
    );
  }
}

const SUSPENDING_IMPORTS = new Set([
  "runtime.park",
  "runtime.gosched",
  "js.await",
  "js.httpGet",
  "runtime.stdinRead",
]);

function isNode() {
  return typeof process !== "undefined" && !!(process.versions && process.versions.node);
}

// Host filesystem and environment for os.* (syscall/js). Methods never throw:
// a JS exception traps Wasm. Browsers default to hasFS=false and ENOSYS.
// installMemFS mounts an in-memory tree so a browser-hosted compiler can read
// sources and GOROOT and write the compiled Wasm back. Node replaces the
// installer via setHostInstaller (lib/wasmgc.js).
let hostRuntimeOpts = null;
let hostInstaller = installBrowserHost;

function setHostInstaller(fn) {
  hostInstaller = typeof fn === "function" ? fn : installBrowserHost;
}

function hostEnvObject() {
  if (hostRuntimeOpts && hostRuntimeOpts.env) return hostRuntimeOpts.env;
  if (typeof globalThis.goEnv === "object" && globalThis.goEnv) return globalThis.goEnv;
  if (typeof process !== "undefined" && process.env) return process.env;
  return {};
}

function errnoResult(err) {
  const code = (err && err.code) || "EIO";
  return { ok: false, code: String(code), message: String((err && err.message) || err) };
}

function noFS(op) {
  return { ok: false, code: "ENOSYS", message: op + ": filesystem not available" };
}

// In-memory filesystem for browser self-hosting. Paths are cleaned Unix paths.
// The live host stays reachable so the page can read compiled output bytes.
let activeMemFS = null;

const memO_WRONLY = 1;
const memO_RDWR = 2;
const memO_CREATE = 1 << 6;
const memO_EXCL = 1 << 7;
const memO_TRUNC = 1 << 9;
const memO_APPEND = 1 << 10;

function memErr(code, message) {
  return { ok: false, code, message: message || code };
}

function memClean(pathName, cwd) {
  let p = String(pathName || "");
  if (!p.startsWith("/")) {
    const base = cwd && cwd !== "/" ? cwd : "";
    p = base + "/" + p;
  }
  const parts = [];
  for (const seg of p.split("/")) {
    if (!seg || seg === ".") continue;
    if (seg === "..") {
      if (parts.length) parts.pop();
      continue;
    }
    parts.push(seg);
  }
  return "/" + parts.join("/");
}

function memParent(pathName) {
  if (pathName === "/") return "/";
  const i = pathName.lastIndexOf("/");
  return i <= 0 ? "/" : pathName.slice(0, i);
}

function memBase(pathName) {
  if (pathName === "/") return "/";
  const i = pathName.lastIndexOf("/");
  return pathName.slice(i + 1);
}

function createMemFSHost(files, opts) {
  const nodes = new Map();
  const children = new Map();
  const fds = new Map();
  let nextFD = 3;
  let cwd = memClean((opts && opts.cwd) || "/", "/");
  const tmpdir = memClean((opts && opts.tmpdir) || "/tmp", "/");

  function ensureDir(pathName) {
    if (nodes.has(pathName)) return nodes.get(pathName).dir;
    nodes.set(pathName, { dir: true, mode: 0o755, mtimeMs: 0, data: null });
    if (!children.has(pathName)) children.set(pathName, new Set());
    if (pathName !== "/") {
      const parent = memParent(pathName);
      ensureDir(parent);
      children.get(parent).add(memBase(pathName));
    }
    return true;
  }

  function putFile(pathName, data) {
    const parent = memParent(pathName);
    ensureDir(parent);
    const bytes = data instanceof Uint8Array ? data : new Uint8Array(data || []);
    const copy = new Uint8Array(bytes.length);
    copy.set(bytes);
    const existed = nodes.has(pathName);
    nodes.set(pathName, { dir: false, mode: 0o644, mtimeMs: 0, data: copy });
    if (!existed) children.get(parent).add(memBase(pathName));
  }

  ensureDir("/");
  ensureDir(tmpdir);
  if (files) {
    const entries = files instanceof Map ? files.entries() : Object.entries(files);
    for (const [name, data] of entries) {
      putFile(memClean(name, "/"), data);
    }
  }
  if (!nodes.has(cwd) || !nodes.get(cwd).dir) cwd = "/";

  function statOf(pathName) {
    const node = nodes.get(pathName);
    if (!node) return null;
    return {
      name: "",
      size: node.dir ? 0 : node.data.length,
      mode: node.mode >>> 0,
      mtimeMs: node.mtimeMs || 0,
      isDir: !!node.dir,
      isSymlink: false,
    };
  }

  function openFlags(flags) {
    const f = flags | 0;
    return {
      write: (f & 3) === memO_WRONLY || (f & 3) === memO_RDWR,
      read: (f & 3) === 0 || (f & 3) === memO_RDWR,
      create: (f & memO_CREATE) !== 0,
      excl: (f & memO_EXCL) !== 0,
      trunc: (f & memO_TRUNC) !== 0,
      append: (f & memO_APPEND) !== 0,
    };
  }

  const host = {
    hasFS: true,
    envList() {
      const env = hostEnvObject();
      const out = [];
      for (const k of Object.keys(env)) {
        if (!Object.prototype.hasOwnProperty.call(env, k)) continue;
        const v = env[k];
        if (v === undefined) continue;
        out.push(String(k) + "=" + String(v));
      }
      return out;
    },
    open(pathName, flags, perm) {
      const path = memClean(pathName, cwd);
      const fl = openFlags(flags);
      let node = nodes.get(path);
      if (!node) {
        if (!fl.create) return memErr("ENOENT", "open " + path);
        const parent = nodes.get(memParent(path));
        if (!parent || !parent.dir) return memErr("ENOENT", "open " + path);
        putFile(path, new Uint8Array());
        node = nodes.get(path);
        if (perm) node.mode = perm & 0o777;
      } else if (fl.create && fl.excl) {
        return memErr("EEXIST", "open " + path);
      }
      if (node.dir && fl.write) return memErr("EISDIR", "open " + path);
      if (fl.trunc && fl.write && !node.dir) node.data = new Uint8Array();
      const fd = nextFD++;
      fds.set(fd, { path, pos: 0, append: fl.append, write: fl.write, read: fl.read || !fl.write });
      return { ok: true, value: fd };
    },
    close(fd) {
      if (!fds.has(fd | 0)) return memErr("EBADF", "close");
      fds.delete(fd | 0);
      return { ok: true };
    },
    read(fd, n, pos) {
      const h = fds.get(fd | 0);
      if (!h) return memErr("EBADF", "read");
      const node = nodes.get(h.path);
      if (!node || node.dir) return memErr("EISDIR", "read");
      const start = pos < 0 ? h.pos : pos | 0;
      if (start >= node.data.length) return { ok: true, n: 0, bytes: new Uint8Array() };
      const end = Math.min(node.data.length, start + (n | 0));
      const bytes = node.data.subarray(start, end);
      if (pos < 0) h.pos = end;
      return { ok: true, n: bytes.length, bytes };
    },
    write(fd, bytes, pos) {
      const h = fds.get(fd | 0);
      if (!h) return memErr("EBADF", "write");
      if (!h.write) return memErr("EBADF", "write");
      const node = nodes.get(h.path);
      if (!node || node.dir) return memErr("EISDIR", "write");
      const src = bytes instanceof Uint8Array ? bytes : new Uint8Array(bytes || []);
      let start = h.append || pos < 0 ? node.data.length : pos | 0;
      if (h.append) start = node.data.length;
      const end = start + src.length;
      if (end > node.data.length) {
        const next = new Uint8Array(end);
        next.set(node.data);
        node.data = next;
      }
      node.data.set(src, start);
      if (pos < 0 || h.append) h.pos = end;
      return { ok: true, n: src.length };
    },
    fstat(fd) {
      const h = fds.get(fd | 0);
      if (!h) return memErr("EBADF", "fstat");
      const st = statOf(h.path);
      if (!st) return memErr("ENOENT", "fstat");
      return { ok: true, value: st };
    },
    stat(pathName) {
      const path = memClean(pathName, cwd);
      const st = statOf(path);
      if (!st) return memErr("ENOENT", "stat " + path);
      return { ok: true, value: st };
    },
    readdir(pathName) {
      const path = memClean(pathName, cwd);
      const node = nodes.get(path);
      if (!node) return memErr("ENOENT", "readdir " + path);
      if (!node.dir) return memErr("ENOTDIR", "readdir " + path);
      const names = Array.from(children.get(path) || []).sort();
      const out = [];
      for (const name of names) {
        const child = path === "/" ? "/" + name : path + "/" + name;
        const st = statOf(child);
        if (!st) continue;
        st.name = name;
        out.push(st);
      }
      return { ok: true, value: out };
    },
    mkdir(pathName) {
      const path = memClean(pathName, cwd);
      if (nodes.has(path)) return memErr("EEXIST", "mkdir " + path);
      const parent = nodes.get(memParent(path));
      if (!parent || !parent.dir) return memErr("ENOENT", "mkdir " + path);
      ensureDir(path);
      return { ok: true };
    },
    mkdirAll(pathName) {
      const path = memClean(pathName, cwd);
      const existing = nodes.get(path);
      if (existing && !existing.dir) return memErr("ENOTDIR", "mkdir " + path);
      ensureDir(path);
      return { ok: true };
    },
    remove(pathName) {
      const path = memClean(pathName, cwd);
      const node = nodes.get(path);
      if (!node) return memErr("ENOENT", "remove " + path);
      if (node.dir && (children.get(path) || new Set()).size > 0) {
        return memErr("EPERM", "remove " + path);
      }
      nodes.delete(path);
      children.delete(path);
      const parent = memParent(path);
      if (children.has(parent)) children.get(parent).delete(memBase(path));
      return { ok: true };
    },
    removeAll(pathName) {
      const path = memClean(pathName, cwd);
      if (path === "/") return memErr("EPERM", "removeAll /");
      const drop = [];
      for (const key of nodes.keys()) {
        if (key === path || key.startsWith(path + "/")) drop.push(key);
      }
      for (const key of drop) {
        nodes.delete(key);
        children.delete(key);
      }
      const parent = memParent(path);
      if (children.has(parent)) children.get(parent).delete(memBase(path));
      return { ok: true };
    },
    rename(from, to) {
      const src = memClean(from, cwd);
      const dst = memClean(to, cwd);
      const node = nodes.get(src);
      if (!node) return memErr("ENOENT", "rename " + src);
      const parent = nodes.get(memParent(dst));
      if (!parent || !parent.dir) return memErr("ENOENT", "rename " + dst);
      if (nodes.has(dst)) host.removeAll(dst);
      const moved = [];
      for (const key of nodes.keys()) {
        if (key === src || key.startsWith(src + "/")) moved.push(key);
      }
      moved.sort();
      for (const key of moved) {
        const next = key === src ? dst : dst + key.slice(src.length);
        nodes.set(next, nodes.get(key));
        if (children.has(key)) children.set(next, children.get(key));
        nodes.delete(key);
        children.delete(key);
      }
      if (children.has(memParent(src))) children.get(memParent(src)).delete(memBase(src));
      children.get(memParent(dst)).add(memBase(dst));
      if (node.dir) {
        // Child name sets still hold old relative names; rebuild from keys.
        for (const key of nodes.keys()) {
          if (!nodes.get(key).dir) continue;
          const set = new Set();
          const prefix = key === "/" ? "/" : key + "/";
          for (const other of nodes.keys()) {
            if (other === key || !other.startsWith(prefix)) continue;
            const rest = other.slice(prefix.length);
            if (!rest.includes("/")) set.add(rest);
          }
          children.set(key, set);
        }
      }
      for (const h of fds.values()) {
        if (h.path === src || h.path.startsWith(src + "/")) {
          h.path = h.path === src ? dst : dst + h.path.slice(src.length);
        }
      }
      return { ok: true };
    },
    getcwd() {
      return { ok: true, value: cwd };
    },
    chdir(pathName) {
      const path = memClean(pathName, cwd);
      const node = nodes.get(path);
      if (!node) return memErr("ENOENT", "chdir " + path);
      if (!node.dir) return memErr("ENOTDIR", "chdir " + path);
      cwd = path;
      return { ok: true };
    },
    tmpdir() {
      return { ok: true, value: tmpdir };
    },
    mkdtemp(dir, pattern) {
      const baseDir = memClean(dir || tmpdir, cwd);
      if (!nodes.has(baseDir) || !nodes.get(baseDir).dir) return memErr("ENOENT", "mkdtemp");
      let prefix = String(pattern || "tmp");
      let suffix = "";
      const star = prefix.lastIndexOf("*");
      if (star >= 0) {
        suffix = prefix.slice(star + 1);
        prefix = prefix.slice(0, star);
      }
      for (let i = 0; i < 10000; i++) {
        const rand = Math.random().toString(16).slice(2) + Date.now().toString(16);
        const path = (baseDir === "/" ? "" : baseDir) + "/" + prefix + rand + suffix;
        if (nodes.has(path)) continue;
        ensureDir(path);
        return { ok: true, value: path };
      }
      return memErr("EEXIST", "mkdtemp exhausted");
    },
    mktemp(dir, pattern) {
      const made = host.mkdtemp(dir, pattern);
      if (!made.ok) return made;
      // mkdtemp created a directory; replace it with an exclusive file.
      host.remove(made.value);
      putFile(made.value, new Uint8Array());
      const opened = host.open(made.value, memO_RDWR, 0o600);
      if (!opened.ok) return opened;
      return { ok: true, path: made.value, fd: opened.value };
    },
    readlink(pathName) {
      const path = memClean(pathName, cwd);
      if (!nodes.has(path)) return memErr("ENOENT", "readlink " + path);
      return memErr("EINVAL", "readlink " + path);
    },
    stdinRead() {
      return Promise.resolve(memErr("ENOSYS", "stdinRead"));
    },
    readFileBytes(pathName, limit) {
      const path = memClean(pathName, cwd);
      const node = nodes.get(path);
      if (!node || node.dir) return null;
      const cap = limit > 0 && node.data.length > limit ? limit : node.data.length;
      return node.data.subarray(0, cap);
    },
  };
  return host;
}

// installMemFS mounts files (path → bytes) and routes os.* through that tree.
// cwd defaults to "/". Call before runWasm; runWasm reinstalls the host.
function installMemFS(files, opts) {
  const mount = () => {
    activeMemFS = createMemFSHost(files, opts || {});
    globalThis.__wasmgcHost = activeMemFS;
  };
  setHostInstaller(mount);
  mount();
}

// memFSRead returns the bytes of a path in the filesystem installed by installMemFS.
function memFSRead(pathName) {
  if (!activeMemFS || typeof activeMemFS.readFileBytes !== "function") return null;
  const buf = activeMemFS.readFileBytes(pathName, 0);
  if (!buf) return null;
  const copy = new Uint8Array(buf.length);
  copy.set(buf);
  return copy;
}

function installBrowserHost() {
  const host = {
    hasFS: false,
    envList() {
      const env = hostEnvObject();
      const out = [];
      for (const k of Object.keys(env)) {
        if (!Object.prototype.hasOwnProperty.call(env, k)) continue;
        const v = env[k];
        if (v === undefined) continue;
        out.push(String(k) + "=" + String(v));
      }
      return out;
    },
    open() { return noFS("open"); },
    close() { return noFS("close"); },
    read() { return noFS("read"); },
    write() { return noFS("write"); },
    fstat() { return noFS("fstat"); },
    stat() { return noFS("stat"); },
    readdir() { return noFS("readdir"); },
    mkdir() { return noFS("mkdir"); },
    mkdirAll() { return noFS("mkdirAll"); },
    remove() { return noFS("remove"); },
    removeAll() { return noFS("removeAll"); },
    rename() { return noFS("rename"); },
    getcwd() { return noFS("getcwd"); },
    chdir() { return noFS("chdir"); },
    tmpdir() { return noFS("tmpdir"); },
    mkdtemp() { return noFS("mkdtemp"); },
    mktemp() { return noFS("mktemp"); },
    readlink() { return noFS("readlink"); },
    stdinRead() {
      return Promise.resolve(noFS("stdinRead"));
    },
    // Optional Node hooks (absent in the browser).
    // writeStdout(fd, bytes), readFileBytes(path) → Uint8Array|null, readWasmFile(path) → Uint8Array
  };
  globalThis.__wasmgcHost = host;
}

function installWasmgcHost() {
  hostInstaller();
}

installWasmgcHost();

let fsTempStash = null;
let fsMkdtempStash = null;

function fsNeg(code) {
  switch (code) {
    case "EPERM":
      return -1;
    case "ENOENT":
      return -2;
    case "EINTR":
      return -4;
    case "EIO":
      return -5;
    case "EBADF":
      return -9;
    case "EAGAIN":
      return -11;
    case "EACCES":
      return -13;
    case "EEXIST":
      return -17;
    case "ENOTDIR":
      return -20;
    case "EISDIR":
      return -21;
    case "EINVAL":
      return -22;
    case "ESPIPE":
      return -29;
    case "EPIPE":
      return -32;
    case "ENOSYS":
      return -38;
    default:
      return -5;
  }
}

function fsCallNum(fn) {
  try {
    return fn() | 0;
  } catch (e) {
    return fsNeg((e && e.code) || "EIO");
  }
}

function fsReadStr(ptr, len) {
  const mem = getMemoryForFS();
  const bytes = new Uint8Array(mem.buffer, ptr >>> 0, len >>> 0);
  return new TextDecoder().decode(bytes);
}

function getMemoryForFS() {
  if (typeof fsMemoryGetter === "function") return fsMemoryGetter();
  throw new Error("wasmgc.js: fs memory used before instantiation");
}

let fsMemoryGetter = null;

function statLine(st) {
  const size = st.size == null ? 0 : Number(st.size);
  return (
    String(size) +
    " " +
    String(st.mode >>> 0) +
    " " +
    String(Math.trunc(st.mtimeMs || 0)) +
    " " +
    (st.isDir ? "1" : "0") +
    " " +
    (st.isSymlink ? "1" : "0")
  );
}

function fsCopyText(text, outPtr, max) {
  return fsCopyTextBytes(new TextEncoder().encode(String(text)), outPtr, max);
}

function fsCopyTextBytes(bytes, outPtr, max) {
  const cap = max >>> 0;
  const n = bytes.length < cap ? bytes.length : cap;
  if (n > 0) {
    const mem = getMemoryForFS();
    new Uint8Array(mem.buffer, outPtr >>> 0, n).set(bytes.subarray(0, n));
  }
  return bytes.length | 0;
}

function goExit(code) {
  const err = new Error(`GoExit:${code}`);
  err.name = "GoExit";
  err.code = code | 0;
  throw err;
}

function hostExit(opts, code) {
  code = code | 0;
  if (opts && typeof opts.onExit === "function") {
    opts.onExit(code);
  }
  if (opts && opts.exitProcess && typeof process !== "undefined" && typeof process.exit === "function") {
    process.exit(code);
  }
}

function programArgsOf(opts) {
  if (opts && opts.programArgs) return opts.programArgs;
  if (typeof globalThis.goArgs !== "undefined" && globalThis.goArgs != null) {
    return Array.from(globalThis.goArgs);
  }
  return [];
}

function writeHost(fd, bytes, opts) {
  const copy = bytes.slice();
  if (fd === 2) {
    if (opts && typeof opts.stderr === "function") {
      opts.stderr(copy);
      return;
    }
  } else if (opts && typeof opts.stdout === "function") {
    opts.stdout(copy);
    return;
  }
  const host = globalThis.__wasmgcHost;
  if (host && typeof host.writeStdout === "function") {
    host.writeStdout(fd === 2 ? 2 : 1, copy);
    return;
  }
  const text = new TextDecoder().decode(copy);
  if (fd === 2) console.error(text);
  else console.log(text);
}

const zoneYearCache = new Map();

function parseGMTOffset(text) {
  const m = /GMT(?:([+-])(\d{1,2})(?::(\d{2}))?(?::(\d{2}))?)?/.exec(text);
  if (!m) return null;
  if (!m[1]) return 0;
  const sign = m[1] === "-" ? -1 : 1;
  return sign * ((+m[2]) * 3600 + (+(m[3] || 0)) * 60 + (+(m[4] || 0)));
}

function zoneFormatters(tz) {
  return {
    off: new Intl.DateTimeFormat("en-US", { timeZone: tz, timeZoneName: "longOffset" }),
    abbr: new Intl.DateTimeFormat("en-US", { timeZone: tz, timeZoneName: "short" }),
    long: new Intl.DateTimeFormat("en-US", { timeZone: tz, timeZoneName: "long" }),
    resolved: null,
  };
}

function partName(fmt, ms) {
  const parts = fmt.formatToParts(new Date(ms));
  for (const p of parts) {
    if (p.type === "timeZoneName") return p.value;
  }
  return "";
}

function zoneYearText(name, year) {
  let tz = name;
  if (!tz) {
    try {
      tz = Intl.DateTimeFormat().resolvedOptions().timeZone || "";
    } catch {
      return null;
    }
  }
  if (!tz) return null;
  year |= 0;
  const cacheKey = tz + ":" + year;
  if (zoneYearCache.has(cacheKey)) return zoneYearCache.get(cacheKey);

  let fmts;
  try {
    fmts = zoneFormatters(tz);
  } catch {
    return null;
  }
  const resolved = fmts.off.resolvedOptions().timeZone || tz;
  fmts.resolved = resolved;

  function offsetAt(ms) {
    return parseGMTOffset(fmts.off.format(new Date(ms)));
  }

  const start = Date.UTC(year, 0, 1);
  const end = Date.UTC(year + 1, 0, 2);
  const step = 12 * 3600 * 1000;

  function longDST(ms) {
    return /daylight|summer/i.test(partName(fmts.long, ms));
  }
  function sampleAt(ms) {
    const off = offsetAt(ms);
    if (off == null) return null;
    return { ms, off, summer: longDST(ms) };
  }

  const samples = [];
  for (let ms = start; ms <= end; ms += step) {
    const s = sampleAt(ms);
    if (!s) return null;
    samples.push(s);
  }
  if (samples.length === 0) return null;

  function changed(a, b) {
    return a.off !== b.off || a.summer !== b.summer;
  }

  const points = [samples[0]];
  for (let i = 1; i < samples.length; i++) {
    if (!changed(samples[i - 1], samples[i])) continue;
    let lo = samples[i - 1].ms;
    let hi = samples[i].ms;
    const before = samples[i - 1];
    while (hi - lo > 1000) {
      const mid = lo + Math.floor((hi - lo) / 2000) * 1000;
      const s = sampleAt(mid);
      if (!s) return null;
      if (!changed(before, s)) lo = mid;
      else hi = mid;
    }
    const s = sampleAt(hi);
    if (!s) return null;
    points.push(s);
  }

  const segs = [];
  for (const p of points) {
    if (segs.length === 0 || segs[segs.length - 1].off !== p.off || segs[segs.length - 1].summer !== p.summer) {
      segs.push(p);
    }
  }

  const offSeq = [];
  for (const s of segs) {
    if (offSeq.length === 0 || offSeq[offSeq.length - 1] !== s.off) offSeq.push(s.off);
  }
  let toggles = false;
  for (let i = 0; i < offSeq.length; i++) {
    for (let j = i + 2; j < offSeq.length; j++) {
      if (offSeq[j] === offSeq[i]) toggles = true;
    }
  }
  let maxOff = segs[0].off;
  for (const s of segs) {
    if (s.off > maxOff) maxOff = s.off;
  }

  function isDST(ms, off, summer) {
    if (summer) return true;
    const long = partName(fmts.long, ms);
    const hasStandard = /standard/i.test(long);
    if (toggles && off === maxOff) return true;
    if (hasStandard) return false;
    if (toggles) return off === maxOff;
    return false;
  }

  const yearStart = Math.floor(Date.UTC(year, 0, 1) / 1000);
  const yearEnd = Math.floor(Date.UTC(year + 1, 0, 1) / 1000);
  const transitions = [];
  for (const s of segs) {
    const unix = Math.floor(s.ms / 1000);
    if (unix > yearEnd) continue;
    if (transitions.length === 0 && unix > yearStart) {
      const abbr0 = (partName(fmts.abbr, start) || "UTC").replace(/\s+/g, "_");
      const dst0 = isDST(start, segs[0].off, segs[0].summer) ? 1 : 0;
      transitions.push(`${yearStart} ${segs[0].off} ${dst0} ${abbr0}`);
    }
    if (unix < yearStart && transitions.length > 0) continue;
    const when = unix < yearStart ? yearStart : unix;
    if (transitions.length > 0) {
      const prev = transitions[transitions.length - 1].split(" ");
      if (+prev[0] === when) continue;
    }
    const abbr = (partName(fmts.abbr, s.ms) || "UTC").replace(/\s+/g, "_");
    const dst = isDST(s.ms, s.off, s.summer) ? 1 : 0;
    transitions.push(`${when} ${s.off} ${dst} ${abbr}`);
  }
  if (transitions.length === 0) {
    const abbr = (partName(fmts.abbr, start) || "UTC").replace(/\s+/g, "_");
    const off = segs[0].off;
    const dst = isDST(start, off, segs[0].summer) ? 1 : 0;
    transitions.push(`${yearStart} ${off} ${dst} ${abbr}`);
  }

  const text = resolved + "\n" + transitions.join("\n") + "\n";
  zoneYearCache.set(cacheKey, text);
  if (resolved !== tz) zoneYearCache.set(resolved + ":" + year, text);
  return text;
}

function copyOut(mem, bytes, outPtr, max) {
  const cap = max >>> 0;
  const n = bytes.length < cap ? bytes.length : cap;
  if (n > 0) {
    new Uint8Array(mem.buffer, outPtr >>> 0, n).set(bytes.subarray(0, n));
  }
  return bytes.length | 0;
}

// Lazy Error.stack capture + wasmgc.pclntab lookup. Go reads cached frames
// through stackWalk / stackPC / stackLine / stackEntry / stackNameBytes /
// stackFileBytes, and resolves a raw PC with stackLookup (FuncForPC).
const wasmStackFrameRE = /wasm-function\[(\d+)\]:0x([0-9a-fA-F]+)/;

function parseWasmStack(stack) {
  const frames = [];
  if (!stack) return frames;
  const lines = String(stack).split(/\n/);
  for (let i = 0; i < lines.length; i++) {
    const m = wasmStackFrameRE.exec(lines[i]);
    if (!m) continue;
    frames.push({
      funcIndex: m[1] >>> 0,
      pc: parseInt(m[2], 16) >>> 0,
    });
  }
  return frames;
}

function captureWasmFrames() {
  const prev = Error.stackTraceLimit;
  try {
    Error.stackTraceLimit = 1000;
    return parseWasmStack(new Error().stack);
  } finally {
    Error.stackTraceLimit = prev;
  }
}

function applyPanicPCs(frames, panicFrames) {
  if (!panicFrames || !frames) return frames;
  const n = frames.length < panicFrames.length ? frames.length : panicFrames.length;
  for (let i = 0; i < n; i++) {
    const panic = panicFrames[i];
    if (panic && panic.funcIndex === frames[i].funcIndex) {
      frames[i] = { pc: panic.pc >>> 0, funcIndex: frames[i].funcIndex };
    }
  }
  return frames;
}

function readUleb32(u8, state) {
  let n = 0;
  let mul = 1;
  for (let k = 0; k < 5; k++) {
    if (state.pos >= u8.length) {
      throw new Error("wasmgc.pclntab: truncated uleb128");
    }
    const b = u8[state.pos++];
    n += (b & 0x7f) * mul;
    if ((b & 0x80) === 0) return n >>> 0;
    mul *= 128;
  }
  throw new Error("wasmgc.pclntab: uleb128 overflow");
}

function decodePclntab(buf) {
  const u8 = buf instanceof Uint8Array ? buf : new Uint8Array(buf);
  if (u8.length < 5) return null;
  if (u8[0] !== 0x57 || u8[1] !== 0x50 || u8[2] !== 0x43 || u8[3] !== 0x4c) {
    return null;
  }
  if (u8[4] !== 1) return null;
  const state = { pos: 5 };
  const nstrings = readUleb32(u8, state);
  const strings = new Array(nstrings);
  const dec = new TextDecoder();
  for (let i = 0; i < nstrings; i++) {
    const len = readUleb32(u8, state);
    if (state.pos + len > u8.length) {
      throw new Error("wasmgc.pclntab: truncated string");
    }
    strings[i] = dec.decode(u8.subarray(state.pos, state.pos + len));
    state.pos += len;
  }
  const nfuncs = readUleb32(u8, state);
  const funcs = new Array(nfuncs);
  for (let i = 0; i < nfuncs; i++) {
    funcs[i] = {
      nameIdx: readUleb32(u8, state),
      entryOff: readUleb32(u8, state),
      endOff: readUleb32(u8, state),
      fileIdx: readUleb32(u8, state),
      line: readUleb32(u8, state),
    };
  }
  const npcs = readUleb32(u8, state);
  const pcs = new Array(npcs);
  let off = 0;
  for (let i = 0; i < npcs; i++) {
    const delta = readUleb32(u8, state);
    off = i === 0 ? delta : (off + delta) >>> 0;
    pcs[i] = {
      off,
      fileIdx: readUleb32(u8, state),
      line: readUleb32(u8, state),
      funcIdx: readUleb32(u8, state),
    };
  }
  return { strings, funcs, pcs };
}

function lookupPclntab(tab, pc) {
  if (!tab || !tab.pcs || tab.pcs.length === 0) return null;
  pc = pc >>> 0;
  let lo = 0;
  let hi = tab.pcs.length - 1;
  let ans = -1;
  while (lo <= hi) {
    const mid = (lo + hi) >> 1;
    if (tab.pcs[mid].off <= pc) {
      ans = mid;
      lo = mid + 1;
    } else {
      hi = mid - 1;
    }
  }
  if (ans < 0) return null;
  const ent = tab.pcs[ans];
  const fn = tab.funcs[ent.funcIdx];
  const name =
    fn && tab.strings[fn.nameIdx] != null ? tab.strings[fn.nameIdx] : "";
  const file = tab.strings[ent.fileIdx] != null ? tab.strings[ent.fileIdx] : "";
  return {
    line: ent.line | 0,
    entry: fn ? fn.entryOff >>> 0 : 0,
    name,
    file,
  };
}

function getPclntab(opts) {
  if (!opts) return null;
  if (opts._pclntab !== undefined) return opts._pclntab;
  const mod = opts._wasmModule;
  if (!mod || typeof WebAssembly.Module.customSections !== "function") {
    opts._pclntab = null;
    return null;
  }
  let sections;
  try {
    sections = WebAssembly.Module.customSections(mod, "wasmgc.pclntab");
  } catch {
    opts._pclntab = null;
    return null;
  }
  if (!sections || sections.length === 0) {
    opts._pclntab = null;
    return null;
  }
  try {
    opts._pclntab = decodePclntab(sections[0]);
  } catch {
    opts._pclntab = null;
  }
  return opts._pclntab;
}

function cachedStackFrame(opts, i) {
  const frames = opts && opts._stackFrames;
  const idx = i | 0;
  if (!frames || idx < 0 || idx >= frames.length) return null;
  return frames[idx];
}

function lookupStackIndex(opts, i) {
  const fr = cachedStackFrame(opts, i);
  if (!fr) return null;
  return lookupPclntab(getPclntab(opts), fr.pc);
}

function utf8Bytes(s) {
  return new TextEncoder().encode(s == null ? "" : String(s));
}

function createScheduler(opts) {
  const waiters = new Map();
  const alreadyReady = new Set();
  const timers = new Map();
  let exportsRef = null;
  let exited = false;

  function attachExports(exports) {
    exportsRef = exports;
  }

  function park(id) {
    id |= 0;
    if (alreadyReady.delete(id)) {
      return id;
    }
    return new Promise((resolve) => {
      waiters.set(id, resolve);
    });
  }

  function ready(id) {
    id |= 0;
    const resolve = waiters.get(id);
    if (resolve) {
      waiters.delete(id);
      if (timers.size > 0 || pendingSpawn > 0) {
        setTimeout(() => resolve(id), 0);
      } else {
        resolve(id);
      }
      return;
    }
    alreadyReady.add(id);
  }

  let pendingSpawn = 0;

  function spawn() {
    pendingSpawn++;
    setTimeout(() => {
      pendingSpawn--;
      if (exited) return;
      const exports = exportsRef;
      if (!exports || typeof exports._sched !== "function") {
        throw new Error("wasmgc.js: runtime.spawn requires export _sched");
      }
      if (typeof WebAssembly.promising !== "function") {
        throw new Error("wasmgc.js: WebAssembly.promising required for spawn");
      }
      const p = WebAssembly.promising(exports._sched)();
      if (p && typeof p.then === "function") {
        p.catch((err) => {
          if (err && err.name === "GoExit") {
            exited = true;
            hostExit(opts, err.code | 0);
            return;
          }
          console.error(err);
          hostExit(opts, 1);
        });
      }
    }, 0);
  }

  function gosched() {
    return new Promise((resolve) => {
      setTimeout(resolve, 0);
    });
  }

  function scheduleTimer(id, lo, hi) {
    id |= 0;
    const ns = BigInt.asIntN(
      64,
      BigInt(lo >>> 0) | (BigInt(hi | 0) << 32n),
    );
    let ms = Number(ns / 1000000n);
    if (ms < 0) ms = 0;
    const maxTimeoutMs = 2147483647;
    if (ms > maxTimeoutMs) ms = maxTimeoutMs;
    if (timers.has(id)) {
      clearTimeout(timers.get(id));
      timers.delete(id);
    }
    const handle = setTimeout(() => {
      timers.delete(id);
      if (!exited) ready(id);
    }, ms);
    timers.set(id, handle);
  }

  function clearTimer(id) {
    id |= 0;
    const handle = timers.get(id);
    if (handle !== undefined) {
      clearTimeout(handle);
      timers.delete(id);
    }
  }

  function markExited() {
    exited = true;
    for (const handle of timers.values()) clearTimeout(handle);
    timers.clear();
  }

  return {
    park,
    ready,
    spawn,
    gosched,
    scheduleTimer,
    clearTimer,
    attachExports,
    markExited,
    _waiters: waiters,
    _alreadyReady: alreadyReady,
  };
}

function buildImports(module, opts) {
  requireJSPI();
  hostRuntimeOpts = opts || null;
  installWasmgcHost();
  if (opts) opts._wasmModule = module;

  const imports = {};
  const declared = WebAssembly.Module.imports(module);
  const needed = declared.filter((i) => i.module === "go");
  opts.needsPromising = true;
  if (needed.length === 0) {
    return imports;
  }

  const go = {};
  imports.go = go;

  let memory = null;
  const getMemory = () => {
    if (memory) return memory;
    throw new Error("wasmgc.js: memory used before instantiation completed");
  };
  fsMemoryGetter = getMemory;
  opts.attachMemory = (m) => {
    memory = m;
  };

  const sched = createScheduler(opts);
  opts.scheduler = sched;
  opts.attachExports = (exports) => {
    sched.attachExports(exports);
    if (typeof exports._jsCallback === "function") {
      opts._jsCallback = exports._jsCallback;
    }
  };

  for (const imp of needed) {
    const name = imp.name;
    let fn;
    switch (name) {
      case "runtime.write":
        fn = (fd, ptr, n) => {
          const mem = getMemory();
          const bytes = new Uint8Array(mem.buffer, ptr >>> 0, n >>> 0);
          writeHost(fd, bytes, opts);
          return n | 0;
        };
        break;
      case "runtime.exit":
        fn = (code) => {
          sched.markExited();
          hostExit(opts, code | 0);
          goExit(code | 0);
        };
        break;
      case "runtime.walltime":
        fn = () => {
          const ms = Date.now();
          const sec = BigInt(Math.floor(ms / 1000));
          const nsec = ((ms % 1000) * 1e6) | 0;
          return [sec, nsec];
        };
        break;
      case "runtime.nanotime":
        fn = () => {
          if (typeof process !== "undefined" && process.hrtime?.bigint) {
            return process.hrtime.bigint();
          }
          return BigInt(Math.floor(performance.now() * 1e6));
        };
        break;
      case "runtime.rand":
        fn = (ptr, n) => {
          const mem = getMemory();
          const view = new Uint8Array(mem.buffer, ptr >>> 0, n >>> 0);
          crypto.getRandomValues(view);
        };
        break;
      case "runtime.park":
        fn = (id) => sched.park(id);
        break;
      case "runtime.ready":
        fn = (id) => sched.ready(id);
        break;
      case "runtime.spawn":
        fn = () => sched.spawn();
        break;
      case "runtime.gosched":
        fn = () => sched.gosched();
        break;
      case "runtime.scheduleTimer":
        fn = (id, lo, hi) => sched.scheduleTimer(id, lo, hi);
        break;
      case "runtime.clearTimer":
        fn = (id) => sched.clearTimer(id);
        break;
      case "runtime.getArgc":
        fn = () => (programArgsOf(opts).length + 1) | 0;
        break;
      case "runtime.stackWalk":
        fn = (skip) => {
          let frames = captureWasmFrames();
          applyPanicPCs(frames, opts._panicPCs);
          let nskip = skip | 0;
          if (nskip < 0) nskip = 0;
          if (nskip > 0) frames = frames.slice(nskip);
          opts._stackFrames = frames;
          return frames.length | 0;
        };
        break;
      case "runtime.stackPC":
        fn = (i) => {
          const fr = cachedStackFrame(opts, i);
          return fr ? fr.pc >>> 0 : 0;
        };
        break;
      case "runtime.stackLine":
        fn = (i) => {
          const hit = lookupStackIndex(opts, i);
          return hit ? hit.line | 0 : 0;
        };
        break;
      case "runtime.stackEntry":
        fn = (i) => {
          const hit = lookupStackIndex(opts, i);
          return hit ? hit.entry >>> 0 : 0;
        };
        break;
      case "runtime.stackNameBytes":
        fn = (i, ptr, max) => {
          const hit = lookupStackIndex(opts, i);
          const bytes = utf8Bytes(hit ? hit.name : "");
          const cap = max >>> 0;
          const n = bytes.length < cap ? bytes.length : cap;
          if (n > 0) {
            const mem = getMemory();
            new Uint8Array(mem.buffer, ptr >>> 0, n).set(bytes.subarray(0, n));
          }
          return bytes.length | 0;
        };
        break;
      case "runtime.stackFileBytes":
        fn = (i, ptr, max) => {
          const hit = lookupStackIndex(opts, i);
          const bytes = utf8Bytes(hit ? hit.file : "");
          const cap = max >>> 0;
          const n = bytes.length < cap ? bytes.length : cap;
          if (n > 0) {
            const mem = getMemory();
            new Uint8Array(mem.buffer, ptr >>> 0, n).set(bytes.subarray(0, n));
          }
          return bytes.length | 0;
        };
        break;
      case "runtime.stackLookup":
        fn = (pc, namePtr, nameMax, filePtr, fileMax) => {
          const hit = lookupPclntab(getPclntab(opts), pc);
          if (!hit) return [0, 0, 0, 0];
          const nameBytes = utf8Bytes(hit.name);
          const fileBytes = utf8Bytes(hit.file);
          const nameCap = nameMax >>> 0;
          const fileCap = fileMax >>> 0;
          const nameN = nameBytes.length < nameCap ? nameBytes.length : nameCap;
          const fileN = fileBytes.length < fileCap ? fileBytes.length : fileCap;
          if (nameN > 0 || fileN > 0) {
            const mem = getMemory();
            if (nameN > 0) {
              new Uint8Array(mem.buffer, namePtr >>> 0, nameN).set(
                nameBytes.subarray(0, nameN),
              );
            }
            if (fileN > 0) {
              new Uint8Array(mem.buffer, filePtr >>> 0, fileN).set(
                fileBytes.subarray(0, fileN),
              );
            }
          }
          return [hit.line | 0, hit.entry >>> 0, nameBytes.length | 0, fileBytes.length | 0];
        };
        break;
      case "runtime.stackLookupLine":
        fn = (pc) => {
          const hit = lookupPclntab(getPclntab(opts), pc);
          return hit ? hit.line | 0 : 0;
        };
        break;
      case "runtime.stackLookupEntry":
        fn = (pc) => {
          const hit = lookupPclntab(getPclntab(opts), pc);
          return hit ? hit.entry >>> 0 : 0;
        };
        break;
      case "runtime.stackLookupNameBytes":
        fn = (pc, ptr, max) => {
          const hit = lookupPclntab(getPclntab(opts), pc);
          const bytes = utf8Bytes(hit ? hit.name : "");
          const cap = max >>> 0;
          const n = bytes.length < cap ? bytes.length : cap;
          if (n > 0) {
            const mem = getMemory();
            new Uint8Array(mem.buffer, ptr >>> 0, n).set(bytes.subarray(0, n));
          }
          return bytes.length | 0;
        };
        break;
      case "runtime.stackLookupFileBytes":
        fn = (pc, ptr, max) => {
          const hit = lookupPclntab(getPclntab(opts), pc);
          const bytes = utf8Bytes(hit ? hit.file : "");
          const cap = max >>> 0;
          const n = bytes.length < cap ? bytes.length : cap;
          if (n > 0) {
            const mem = getMemory();
            new Uint8Array(mem.buffer, ptr >>> 0, n).set(bytes.subarray(0, n));
          }
          return bytes.length | 0;
        };
        break;
      case "runtime.notePanicStack":
        fn = () => {
          opts._panicPCs = captureWasmFrames();
        };
        break;
      case "runtime.clearPanicStack":
        fn = () => {
          opts._panicPCs = null;
        };
        break;
      case "runtime.getArg":
        fn = (i, ptr, max) => {
          const args = programArgsOf(opts);
          const idx = i | 0;
          let s = "";
          if (idx === 0) {
            s = opts.argv0 != null ? String(opts.argv0) : "wasm";
          } else if (idx > 0 && idx - 1 < args.length) {
            s = String(args[idx - 1]);
          }
          const bytes = new TextEncoder().encode(s);
          const cap = max >>> 0;
          const n = bytes.length < cap ? bytes.length : cap;
          if (n > 0) {
            const mem = getMemory();
            new Uint8Array(mem.buffer, ptr >>> 0, n).set(bytes.subarray(0, n));
          }
          return bytes.length | 0;
        };
        break;
      case "runtime.readFile":
        fn = (pathPtr, pathLen, outPtr, max) => {
          const mem = getMemory();
          const pathBytes = new Uint8Array(
            mem.buffer,
            pathPtr >>> 0,
            pathLen >>> 0,
          );
          const path = new TextDecoder().decode(pathBytes);
          if (!path) {
            return -1;
          }
          const host = globalThis.__wasmgcHost;
          if (!host || typeof host.readFileBytes !== "function") {
            return -1;
          }
          const limit = (10 << 20) + 1;
          let buf;
          try {
            buf = host.readFileBytes(path, limit);
          } catch {
            return -1;
          }
          if (!buf) return -1;
          const length = buf.length;
          const cap = max >>> 0;
          const n = length < cap ? length : cap;
          if (n > 0) {
            new Uint8Array(mem.buffer, outPtr >>> 0, n).set(buf.subarray(0, n));
          }
          return length | 0;
        };
        break;
      case "runtime.zoneDump":
        fn = (namePtr, nameLen, year, outPtr, max) => {
          const mem = getMemory();
          const nameBytes = new Uint8Array(mem.buffer, namePtr >>> 0, nameLen >>> 0);
          const name = new TextDecoder().decode(nameBytes);
          const text = zoneYearText(name, year);
          if (text == null) return -1;
          return copyOut(mem, new TextEncoder().encode(text), outPtr, max);
        };
        break;
      case "runtime.getEnv":
        fn = (keyPtr, keyLen, outPtr, max) => {
          const mem = getMemory();
          const keyBytes = new Uint8Array(
            mem.buffer,
            keyPtr >>> 0,
            keyLen >>> 0,
          );
          const key = new TextDecoder().decode(keyBytes);
          const env = hostEnvObject();
          if (!Object.prototype.hasOwnProperty.call(env, key)) {
            return -1;
          }
          const bytes = new TextEncoder().encode(String(env[key]));
          const cap = max >>> 0;
          const n = bytes.length < cap ? bytes.length : cap;
          if (n > 0) {
            new Uint8Array(mem.buffer, outPtr >>> 0, n).set(bytes.subarray(0, n));
          }
          return bytes.length | 0;
        };
        break;
      case "runtime.fsHas":
        fn = () => (globalThis.__wasmgcHost && globalThis.__wasmgcHost.hasFS ? 1 : 0);
        break;
      case "runtime.fsOpen":
        fn = (pathPtr, pathLen, flag, perm) => fsCallNum(() => {
          const path = fsReadStr(pathPtr, pathLen);
          const r = globalThis.__wasmgcHost.open(path, flag | 0, perm | 0);
          if (!r.ok) return fsNeg(r.code);
          return r.value | 0;
        });
        break;
      case "runtime.fsClose":
        fn = (fd) => fsCallNum(() => {
          const r = globalThis.__wasmgcHost.close(fd | 0);
          return r.ok ? 0 : fsNeg(r.code);
        });
        break;
      case "runtime.fsRead":
        fn = (fd, ptr, n, off) => fsCallNum(() => {
          const r = globalThis.__wasmgcHost.read(fd | 0, n | 0, off | 0);
          if (!r.ok) return fsNeg(r.code);
          const got = r.n | 0;
          if (got > 0) {
            const mem = getMemory();
            new Uint8Array(mem.buffer, ptr >>> 0, got).set(r.bytes.subarray(0, got));
          }
          return got;
        });
        break;
      case "runtime.fsWrite":
        fn = (fd, ptr, n, off) => fsCallNum(() => {
          const mem = getMemory();
          const bytes = new Uint8Array(mem.buffer, ptr >>> 0, n >>> 0);
          const r = globalThis.__wasmgcHost.write(fd | 0, bytes, off | 0);
          if (!r.ok) return fsNeg(r.code);
          return r.n | 0;
        });
        break;
      case "runtime.fsStat":
        fn = (pathPtr, pathLen, follow, outPtr, max) => fsCallNum(() => {
          const path = fsReadStr(pathPtr, pathLen);
          const r = globalThis.__wasmgcHost.stat(path, follow | 0);
          if (!r.ok) return fsNeg(r.code);
          return fsCopyText(statLine(r.value), outPtr, max);
        });
        break;
      case "runtime.fsFstat":
        fn = (fd, outPtr, max) => fsCallNum(() => {
          const r = globalThis.__wasmgcHost.fstat(fd | 0);
          if (!r.ok) return fsNeg(r.code);
          return fsCopyText(statLine(r.value), outPtr, max);
        });
        break;
      case "runtime.fsReadDir":
        fn = (pathPtr, pathLen, outPtr, max) => fsCallNum(() => {
          const path = fsReadStr(pathPtr, pathLen);
          const r = globalThis.__wasmgcHost.readdir(path);
          if (!r.ok) return fsNeg(r.code);
          let text = "";
          for (const e of r.value) {
            text += e.name + "\t" + statLine(e) + "\n";
          }
          return fsCopyText(text, outPtr, max);
        });
        break;
      case "runtime.fsMkdir":
        fn = (pathPtr, pathLen, perm) => fsCallNum(() => {
          const r = globalThis.__wasmgcHost.mkdir(fsReadStr(pathPtr, pathLen), perm | 0);
          return r.ok ? 0 : fsNeg(r.code);
        });
        break;
      case "runtime.fsMkdirAll":
        fn = (pathPtr, pathLen, perm) => fsCallNum(() => {
          const r = globalThis.__wasmgcHost.mkdirAll(fsReadStr(pathPtr, pathLen), perm | 0);
          return r.ok ? 0 : fsNeg(r.code);
        });
        break;
      case "runtime.fsRemove":
        fn = (pathPtr, pathLen) => fsCallNum(() => {
          const r = globalThis.__wasmgcHost.remove(fsReadStr(pathPtr, pathLen));
          return r.ok ? 0 : fsNeg(r.code);
        });
        break;
      case "runtime.fsRemoveAll":
        fn = (pathPtr, pathLen) => fsCallNum(() => {
          const r = globalThis.__wasmgcHost.removeAll(fsReadStr(pathPtr, pathLen));
          return r.ok ? 0 : fsNeg(r.code);
        });
        break;
      case "runtime.fsRename":
        fn = (oldPtr, oldLen, newPtr, newLen) => fsCallNum(() => {
          const r = globalThis.__wasmgcHost.rename(fsReadStr(oldPtr, oldLen), fsReadStr(newPtr, newLen));
          return r.ok ? 0 : fsNeg(r.code);
        });
        break;
      case "runtime.fsGetwd":
        fn = (outPtr, max) => fsCallNum(() => {
          const r = globalThis.__wasmgcHost.getcwd();
          if (!r.ok) return fsNeg(r.code);
          return fsCopyText(String(r.value), outPtr, max);
        });
        break;
      case "runtime.fsChdir":
        fn = (pathPtr, pathLen) => fsCallNum(() => {
          const r = globalThis.__wasmgcHost.chdir(fsReadStr(pathPtr, pathLen));
          return r.ok ? 0 : fsNeg(r.code);
        });
        break;
      case "runtime.fsTempDir":
        fn = (outPtr, max) => fsCallNum(() => {
          const r = globalThis.__wasmgcHost.tmpdir();
          if (!r.ok) return fsNeg(r.code);
          return fsCopyText(String(r.value), outPtr, max);
        });
        break;
      case "runtime.fsMkdtemp":
        fn = (dirPtr, dirLen, patPtr, patLen, outPtr, max) => fsCallNum(() => {
          if (fsMkdtempStash) {
            const bytes = fsMkdtempStash;
            if ((max | 0) === 0) return bytes.length | 0;
            fsMkdtempStash = null;
            return fsCopyTextBytes(bytes, outPtr, max);
          }
          const r = globalThis.__wasmgcHost.mkdtemp(fsReadStr(dirPtr, dirLen), fsReadStr(patPtr, patLen));
          if (!r.ok) return fsNeg(r.code);
          const bytes = new TextEncoder().encode(String(r.value));
          fsMkdtempStash = bytes;
          if ((max | 0) === 0) return bytes.length | 0;
          fsMkdtempStash = null;
          return fsCopyTextBytes(bytes, outPtr, max);
        });
        break;
      case "runtime.fsMktemp":
        fn = (dirPtr, dirLen, patPtr, patLen, outPtr, max) => fsCallNum(() => {
          if ((max | 0) === 0 && fsTempStash) {
            return fsTempStash.pathBytes.length | 0;
          }
          if ((max | 0) > 0 && fsTempStash) {
            const stash = fsTempStash;
            fsTempStash = null;
            fsCopyTextBytes(stash.pathBytes, outPtr, max);
            return stash.fd | 0;
          }
          const r = globalThis.__wasmgcHost.mktemp(fsReadStr(dirPtr, dirLen), fsReadStr(patPtr, patLen));
          if (!r.ok) return fsNeg(r.code);
          const pathBytes = new TextEncoder().encode(String(r.path));
          fsTempStash = { fd: r.fd | 0, pathBytes };
          if ((max | 0) === 0) return pathBytes.length | 0;
          fsTempStash = null;
          fsCopyTextBytes(pathBytes, outPtr, max);
          return r.fd | 0;
        });
        break;
      case "runtime.fsReadlink":
        fn = (pathPtr, pathLen, outPtr, max) => fsCallNum(() => {
          const r = globalThis.__wasmgcHost.readlink(fsReadStr(pathPtr, pathLen));
          if (!r.ok) return fsNeg(r.code);
          return fsCopyText(String(r.value), outPtr, max);
        });
        break;
      case "runtime.envList":
        fn = (outPtr, max) => fsCallNum(() => {
          const list = globalThis.__wasmgcHost.envList();
          return fsCopyText(list.join("\n"), outPtr, max);
        });
        break;
      case "runtime.stdinRead":
        fn = async (ptr, n) => {
          const r = await globalThis.__wasmgcHost.stdinRead(n | 0);
          if (!r.ok) return fsNeg(r.code);
          const got = r.n | 0;
          if (got > 0) {
            const mem = getMemory();
            new Uint8Array(mem.buffer, ptr >>> 0, got).set(r.bytes.subarray(0, got));
          }
          return got;
        };
        break;
      case "js.get":
        fn = (obj, prop) => obj[prop];
        break;
      case "js.set":
        fn = (obj, prop, val) => {
          obj[prop] = val;
        };
        break;
      case "js.call":
        fn = (obj, name, a0, a1, a2, argc) => {
          const n = argc | 0;
          const args = [];
          if (n > 0) args.push(a0);
          if (n > 1) args.push(a1);
          if (n > 2) args.push(a2);
          opts._inGoImport = (opts._inGoImport | 0) + 1;
          try {
            if (name == null) {
              return obj(...args);
            }
            return obj[name](...args);
          } finally {
            opts._inGoImport--;
          }
        };
        break;
      case "js.new":
        fn = (ctor, a0, a1, a2, argc) => {
          const n = argc | 0;
          const args = [];
          if (n > 0) args.push(a0);
          if (n > 1) args.push(a1);
          if (n > 2) args.push(a2);
          opts._inGoImport = (opts._inGoImport | 0) + 1;
          try {
            return new ctor(...args);
          } finally {
            opts._inGoImport--;
          }
        };
        break;
      case "js.makeFunc":
        fn = (id) => {
          const iid = id | 0;
          return function (...args) {
            const cb = opts._jsCallback;
            if (typeof cb !== "function") {
              throw new Error("wasmgc.js: _jsCallback not exported");
            }
            const argArr = Array.from(args);
            if ((opts._inGoImport | 0) > 0) {
              return cb(iid, this, argArr);
            }
            const call = WebAssembly.promising(cb);
            return call(iid, this, argArr);
          };
        };
        break;
      case "js.instanceOf":
        fn = (v, t) => {
          try {
            return v instanceof t ? 1 : 0;
          } catch {
            return 0;
          }
        };
        break;
      case "js.value":
        fn = (kind, num, ptr, len) => {
          switch (kind | 0) {
            case 0:
              return undefined;
            case 1:
              return null;
            case 2:
              return !!num;
            case 3:
              return num;
            case 4: {
              const mem = getMemory();
              const bytes = new Uint8Array(mem.buffer, ptr >>> 0, len >>> 0);
              return new TextDecoder().decode(bytes);
            }
            case 5:
              return globalThis;
            default:
              return undefined;
          }
        };
        break;
      case "js.await":
        fn = async (p) => {
          try {
            return [1, await Promise.resolve(p)];
          } catch (e) {
            return [0, e == null ? "error" : String(e)];
          }
        };
        break;
      case "js.stringCopy":
        fn = (v, ptr, max) => {
          const s = v == null ? "" : String(v);
          const bytes = new TextEncoder().encode(s);
          const cap = max >>> 0;
          const n = bytes.length < cap ? bytes.length : cap;
          if (n > 0) {
            const mem = getMemory();
            new Uint8Array(mem.buffer, ptr >>> 0, n).set(bytes.subarray(0, n));
          }
          return bytes.length | 0;
        };
        break;
      case "js.number":
        fn = (v) => Number(v);
        break;
      case "js.truthy":
        fn = (v) => (v ? 1 : 0);
        break;
      case "js.typeof":
        fn = (v) => {
          if (v === undefined) return 0;
          if (v === null) return 1;
          switch (typeof v) {
            case "boolean":
              return 2;
            case "number":
              return 3;
            case "string":
              return 4;
            case "symbol":
              return 5;
            case "function":
              return 7;
            default:
              return 6;
          }
        };
        break;
      case "js.equal":
        fn = (a, b) => (a === b ? 1 : 0);
        break;
      case "js.httpGet":
        fn = async (url) => {
          try {
            const res = await fetch(String(url));
            const text = await res.text();
            return [1, res.status | 0, text];
          } catch (e) {
            return [0, 0, e == null ? "error" : String(e)];
          }
        };
        break;
      default:
        throw new Error(`wasmgc.js: unknown import go.${name}`);
    }

    if (SUSPENDING_IMPORTS.has(name)) {
      go[name] = new WebAssembly.Suspending(fn);
    } else {
      go[name] = fn;
    }
  }

  return imports;
}

async function runInstance(instance, opts) {
  requireJSPI();
  if (opts.exitProcess === undefined) {
    opts.exitProcess = isNode();
  }

  if (opts.attachMemory) {
    const mem = instance.exports.memory;
    if (mem) opts.attachMemory(mem);
  }
  if (opts.attachExports) {
    opts.attachExports(instance.exports);
  }

  const run = instance.exports.run;
  if (typeof run !== "function") {
    throw new Error("wasmgc.js: module has no exported function run");
  }

  const call = WebAssembly.promising(run);

  try {
    const result = call();
    if (result && typeof result.then === "function") {
      await result.then(() => {
        if (opts.scheduler) opts.scheduler.markExited();
        hostExit(opts, 0);
      });
    } else if (opts.scheduler) {
      opts.scheduler.markExited();
      hostExit(opts, 0);
    }
    return 0;
  } catch (e) {
    if (e && e.name === "GoExit") {
      if (opts.scheduler) opts.scheduler.markExited();
      hostExit(opts, e.code | 0);
      return e.code | 0;
    }
    throw e;
  }
}

async function loadWasmSource(source) {
  if (source instanceof WebAssembly.Module) return source;
  if (source instanceof ArrayBuffer) return new Uint8Array(source);
  if (ArrayBuffer.isView(source)) {
    return new Uint8Array(source.buffer, source.byteOffset, source.byteLength);
  }
  if (typeof Response !== "undefined" && source instanceof Response) {
    return new Uint8Array(await source.arrayBuffer());
  }
  if (typeof URL !== "undefined" && source instanceof URL) {
    source = source.href;
  }
  if (typeof source !== "string") {
    throw new Error("wasmgc.js: wasm source must be a URL, Response, or bytes");
  }
  if (!/^(https?|file|blob):/i.test(source)) {
    const host = globalThis.__wasmgcHost;
    if (host && typeof host.readWasmFile === "function") {
      return host.readWasmFile(source);
    }
  }
  const res = await fetch(source);
  if (!res.ok) {
    throw new Error(`wasmgc.js: fetch ${source} failed: ${res.status}`);
  }
  return new Uint8Array(await res.arrayBuffer());
}

async function runWasm(source, opts = {}) {
  requireJSPI();
  hostRuntimeOpts = opts;
  installWasmgcHost();
  if (opts.exitProcess === undefined) {
    opts.exitProcess = false;
  }
  if (!opts.programArgs) {
    opts.programArgs = programArgsOf(opts);
  }
  const loaded = await loadWasmSource(source);
  const module = loaded instanceof WebAssembly.Module
    ? loaded
    : await WebAssembly.compile(loaded);
  const importObject = buildImports(module, opts);
  const instance = await WebAssembly.instantiate(module, importObject);
  return runInstance(instance, opts);
}

export {
  buildImports,
  createScheduler,
  runInstance,
  runWasm,
  zoneYearText,
  SUSPENDING_IMPORTS,
  setHostInstaller,
  hostEnvObject,
  errnoResult,
  noFS,
  isNode,
  installMemFS,
  memFSRead,
};

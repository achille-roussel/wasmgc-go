#!/usr/bin/env node
// Host glue for wasmgc-go modules. See docs/design/07-host-and-js.md.
//
// Instantiates a module, supplies the imports the module declares, wraps
// suspending imports in WebAssembly.Suspending, and always calls exports
// under WebAssembly.promising. JSPI is required (Node.js 25+); there is no
// opt-out for non-parking programs.
//
// Park / ready / spawn implement the JSPI scheduler in docs/design/04:
// spawn is a macrotask (setTimeout 0) calling promising(_sched); the main
// export's promise reaction exits as a microtask, so a returning main does
// not run queued goroutines, while a parked main does.

function requireJSPI() {
  if (
    typeof WebAssembly.Suspending !== "function" ||
    typeof WebAssembly.promising !== "function"
  ) {
    throw new Error(
      `wasmgc.js: JSPI required (WebAssembly.Suspending / promising). ` +
        `Need Node.js 25+ (JSPI on by default). See docs/design/07-host-and-js.md.`,
    );
  }
}

const SUSPENDING_IMPORTS = new Set([
  "runtime.park",
  "runtime.gosched",
  "js.await", // suspending; js.call returns Promises as externref (07)
  "js.httpGet",
  "runtime.stdinRead",
]);

// Node builtins are loaded only on Node. A static "node:" import makes the
// browser refuse the module, and docs/design/07 requires one glue file.
let nodeFS = null;
let nodePath = null;
let nodeURL = null;
let nodeOS = null;

function isNode() {
  return typeof process !== "undefined" && !!(process.versions && process.versions.node);
}

async function ensureNode() {
  if (!isNode() || nodeFS) return;
  nodeFS = await import("node:fs");
  nodePath = await import("node:path");
  nodeURL = await import("node:url");
  nodeOS = await import("node:os");
}

// Harnesses import this module and then call buildImports synchronously.
// Finish the Node load during module evaluation so writeSync and readFile
// are available before the first import runs.
if (isNode()) {
  await ensureNode();
}

// Host filesystem and environment for os.* (syscall/js). Methods never throw:
// a JS exception traps Wasm. Browsers get hasFS=false and ENOSYS on file ops.
let hostRuntimeOpts = null;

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

function statPayload(st, name) {
  return {
    name: name || "",
    size: Number(st.size) || 0,
    mode: (st.mode & 0o777) >>> 0,
    mtimeMs: Number(st.mtimeMs) || 0,
    isDir: !!st.isDirectory(),
    isSymlink: !!st.isSymbolicLink(),
  };
}

function tempPrefix(dir, pattern) {
  let prefix = String(pattern || "tmp");
  const star = prefix.lastIndexOf("*");
  let suffix = "";
  if (star >= 0) {
    suffix = prefix.slice(star + 1);
    prefix = prefix.slice(0, star);
  }
  const rand = Math.random().toString(16).slice(2) + Date.now().toString(16);
  const base = prefix + rand + suffix;
  if (!dir) return base;
  const sep = dir.endsWith("/") ? "" : "/";
  return dir + sep + base;
}

function installWasmgcHost() {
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
  };
  if (nodeFS) {
    host.hasFS = true;
    host.open = (path, flags, perm) => {
      try {
        const fd = nodeFS.openSync(String(path), flags | 0, perm | 0);
        return { ok: true, value: fd | 0 };
      } catch (e) {
        return errnoResult(e);
      }
    };
    host.close = (fd) => {
      try {
        nodeFS.closeSync(fd | 0);
        return { ok: true };
      } catch (e) {
        return errnoResult(e);
      }
    };
    host.read = (fd, n, pos) => {
      try {
        const len = n | 0;
        const buf = Buffer.alloc(len);
        const position = pos < 0 ? null : pos;
        const got = nodeFS.readSync(fd | 0, buf, 0, len, position);
        return { ok: true, n: got | 0, bytes: new Uint8Array(buf.subarray(0, got)) };
      } catch (e) {
        return errnoResult(e);
      }
    };
    host.write = (fd, bytes, pos) => {
      try {
        const src = bytes instanceof Uint8Array ? bytes : new Uint8Array(bytes || []);
        const position = pos < 0 ? null : pos;
        const n = nodeFS.writeSync(fd | 0, src, 0, src.length, position);
        return { ok: true, n: n | 0 };
      } catch (e) {
        return errnoResult(e);
      }
    };
    host.fstat = (fd) => {
      try {
        const st = nodeFS.fstatSync(fd | 0);
        return { ok: true, value: statPayload(st, "") };
      } catch (e) {
        return errnoResult(e);
      }
    };
    host.stat = (path, follow) => {
      try {
        const st = follow ? nodeFS.statSync(String(path)) : nodeFS.lstatSync(String(path));
        return { ok: true, value: statPayload(st, String(path)) };
      } catch (e) {
        return errnoResult(e);
      }
    };
    host.readdir = (path) => {
      try {
        const names = nodeFS.readdirSync(String(path));
        names.sort();
        const out = [];
        for (const name of names) {
          const child = String(path).replace(/\/+$/, "") + "/" + name;
          let st;
          try {
            st = nodeFS.lstatSync(child);
          } catch (e) {
            // Entry disappeared between readdir and lstat (for example a
            // /proc/self/fd name). Skip it the way Go's directory reader does.
            if (e && e.code === "ENOENT") continue;
            return errnoResult(e);
          }
          const payload = statPayload(st, name);
          out.push(payload);
        }
        return { ok: true, value: out };
      } catch (e) {
        return errnoResult(e);
      }
    };
    host.mkdir = (path, perm) => {
      try {
        nodeFS.mkdirSync(String(path), perm | 0);
        return { ok: true };
      } catch (e) {
        return errnoResult(e);
      }
    };
    host.mkdirAll = (path, perm) => {
      try {
        nodeFS.mkdirSync(String(path), { recursive: true, mode: perm | 0 });
        return { ok: true };
      } catch (e) {
        return errnoResult(e);
      }
    };
    host.remove = (path) => {
      try {
        nodeFS.unlinkSync(String(path));
        return { ok: true };
      } catch (e) {
        if (e && e.code === "EISDIR") {
          try {
            nodeFS.rmdirSync(String(path));
            return { ok: true };
          } catch (e2) {
            return errnoResult(e2);
          }
        }
        if (e && (e.code === "EPERM" || e.code === "EISDIR")) {
          try {
            nodeFS.rmdirSync(String(path));
            return { ok: true };
          } catch (e2) {
            return errnoResult(e2);
          }
        }
        return errnoResult(e);
      }
    };
    host.removeAll = (path) => {
      try {
        nodeFS.rmSync(String(path), { recursive: true, force: true });
        return { ok: true };
      } catch (e) {
        return errnoResult(e);
      }
    };
    host.rename = (from, to) => {
      try {
        nodeFS.renameSync(String(from), String(to));
        return { ok: true };
      } catch (e) {
        return errnoResult(e);
      }
    };
    host.getcwd = () => {
      try {
        return { ok: true, value: process.cwd() };
      } catch (e) {
        return errnoResult(e);
      }
    };
    host.chdir = (path) => {
      try {
        process.chdir(String(path));
        return { ok: true };
      } catch (e) {
        return errnoResult(e);
      }
    };
    host.tmpdir = () => {
      try {
        if (nodeOS && typeof nodeOS.tmpdir === "function") {
          return { ok: true, value: nodeOS.tmpdir() };
        }
        if (typeof process !== "undefined" && process.env && process.env.TMPDIR) {
          return { ok: true, value: process.env.TMPDIR };
        }
        return { ok: true, value: "/tmp" };
      } catch (e) {
        return errnoResult(e);
      }
    };
    host.mkdtemp = (dir, pattern) => {
      try {
        // Node's mkdtempSync appends random characters to the prefix; it does
        // not replace a trailing "XXXXXX". Build the name the way Go does:
        // random text replaces the last "*", or is appended when there is none.
        let prefix = String(pattern || "tmp");
        let suffix = "";
        const star = prefix.lastIndexOf("*");
        if (star >= 0) {
          suffix = prefix.slice(star + 1);
          prefix = prefix.slice(0, star);
        }
        const baseDir = String(dir || "");
        for (let i = 0; i < 10000; i++) {
          const rand = Math.random().toString(16).slice(2) + Date.now().toString(16);
          const name = prefix + rand + suffix;
          const path = !baseDir ? name : (baseDir.endsWith("/") ? baseDir + name : baseDir + "/" + name);
          try {
            nodeFS.mkdirSync(path, 0o700);
            return { ok: true, value: path };
          } catch (e) {
            if (!e || e.code !== "EEXIST") return errnoResult(e);
          }
        }
        return { ok: false, code: "EEXIST", message: "mkdirtemp: exhausted names" };
      } catch (e) {
        return errnoResult(e);
      }
    };
    host.mktemp = (dir, pattern) => {
      try {
        for (let i = 0; i < 10000; i++) {
          const path = tempPrefix(String(dir), String(pattern || "tmp"));
          try {
            const fd = nodeFS.openSync(path, "wx", 0o600);
            return { ok: true, path, fd: fd | 0 };
          } catch (e) {
            if (!e || e.code !== "EEXIST") return errnoResult(e);
          }
        }
        return { ok: false, code: "EEXIST", message: "createtemp: exhausted names" };
      } catch (e) {
        return errnoResult(e);
      }
    };
    host.readlink = (path) => {
      try {
        return { ok: true, value: nodeFS.readlinkSync(String(path)) };
      } catch (e) {
        return errnoResult(e);
      }
    };
    host.stdinRead = (n) => {
      const len = n | 0;
      return new Promise((resolve) => {
        const buf = Buffer.alloc(len);
        nodeFS.read(0, buf, 0, len, null, (err, bytesRead) => {
          if (err) {
            resolve(errnoResult(err));
            return;
          }
          resolve({
            ok: true,
            n: bytesRead | 0,
            bytes: new Uint8Array(buf.subarray(0, bytesRead)),
          });
        });
      });
    };
  }
  globalThis.__wasmgcHost = host;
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
  // Do not truncate with `| 0` (ToInt32): FileInfo.Size is int64.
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

function parseArgs(argv) {
  // node lib/wasmgc.js [wasm-path] [-- args...]
  const args = argv.slice(2);
  let wasmPath = null;
  const programArgs = [];
  let sawDashDash = false;
  for (const a of args) {
    if (sawDashDash) {
      programArgs.push(a);
      continue;
    }
    if (a === "--") {
      sawDashDash = true;
      continue;
    }
    if (wasmPath === null && !a.startsWith("-")) {
      wasmPath = a;
      continue;
    }
    programArgs.push(a);
  }
  if (wasmPath === null) {
    // Default: sibling empty M0 module for smoke tests, else prog.wasm next to this file.
    const dir = nodePath.dirname(nodeURL.fileURLToPath(import.meta.url));
    const m0 = nodePath.resolve(dir, "..", "testdata", "m0", "empty.wasm");
    const sibling = nodePath.resolve(dir, "prog.wasm");
    try {
      nodeFS.readFileSync(m0);
      wasmPath = m0;
    } catch {
      wasmPath = sibling;
    }
  }
  return { wasmPath: nodePath.resolve(wasmPath), programArgs };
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
  // Node CLI exits the process. The browser must not: the page stays up and
  // runWasm resolves with the code (docs/design/07).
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
  // Copy: the memory view is only valid for this turn, and a callback may retain it.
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
  if (nodeFS && typeof process !== "undefined" && process.stdout) {
    nodeFS.writeSync(fd === 2 ? 2 : 1, copy);
    return;
  }
  // Browser default (07): decode the chunk. fd 2 goes to console.error.
  const text = new TextDecoder().decode(copy);
  if (fd === 2) console.error(text);
  else console.log(text);
}

const zoneYearCache = new Map(); // key: tz + ":" + year → text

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

// zoneYearText builds one UTC year's transitions from Intl.
// Empty name means the runtime local zone. Abbreviations are the host's short
// names and can differ from Go's TZif abbreviations; offsets are seconds east of UTC.
// IsDST uses long names (Daylight/Summer) and whether the year has a returning
// offset toggle (not a one-way permanent shift like Europe/Istanbul 2016).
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

  // Coarse probe across the year (and a day past the end), then binary-search
  // any change in offset or in the long-name DST hint. Same-offset name changes
  // matter for Europe/Istanbul 2016 (EEST → Türkiye Standard Time at +03).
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

  // Compress consecutive identical (off, summer) states.
  const segs = [];
  for (const p of points) {
    if (segs.length === 0 || segs[segs.length - 1].off !== p.off || segs[segs.length - 1].summer !== p.summer) {
      segs.push(p);
    }
  }

  // Returning offset toggle (A→B→A). A one-way permanent shift does not return.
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
    // Returning toggle: larger offset is DST even when named "Standard"
    // (Europe/Dublin summer is "Irish Standard Time").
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

/** Host-side park/ready/spawn/timer state for one instantiation. */
function createScheduler(opts) {
  const waiters = new Map(); // park id -> resolve
  const alreadyReady = new Set();
  const timers = new Map(); // park id -> timeout handle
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
      // When host timers are armed, resume on a macrotask so setTimeout can
      // fire between park/ready turns (AfterFuncStarvation / go.dev/issue/65178).
      // Also yield while a spawn is still queued: a channel ping-pong that
      // resumes synchronously never returns to the event loop, so the timer
      // goroutine's spawn never runs and the timer is never armed.
      // With no timers and no pending spawn, resolve synchronously so
      // M7/chan tests settle before Node drains the event loop.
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
    // ns is i64 split into two i32 limbs (07).
    const ns = BigInt.asIntN(
      64,
      BigInt(lo >>> 0) | (BigInt(hi | 0) << 32n),
    );
    let ms = Number(ns / 1000000n);
    if (ms < 0) ms = 0;
    // Node/browsers store setTimeout delay as a signed 32-bit int; values
    // above 2^31-1 wrap to a ~1ms timeout, so Sleep(max int64) returned
    // immediately (TestOverflowSleep). Cap at the spec maximum.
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
    // Test/introspection hooks (not imports).
    _waiters: waiters,
    _alreadyReady: alreadyReady,
  };
}

function buildImports(module, opts) {
  requireJSPI();
  hostRuntimeOpts = opts || null;
  installWasmgcHost();

  const imports = {};
  const declared = WebAssembly.Module.imports(module);
  const needed = declared.filter((i) => i.module === "go");
  // JSPI is always on: promising(run) even when the module declares no go.* imports.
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
  // Filled after instantiate.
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
        // argv[0] is a synthetic program name; remaining slots are programArgs
        // (matches Go os.Args after `// run arg1 arg2` → len 3).
        fn = () => (programArgsOf(opts).length + 1) | 0;
        break;
      case "runtime.getArg":
        // Copy argv[i] UTF-8 into linear memory at ptr (up to max bytes).
        // Returns the full byte length so max=0 queries length (07).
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
        // readFile(pathPtr, pathLen, outPtr, max) → byte length, or -1.
        // max=0 queries length. Relative paths resolve against the process cwd.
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
          if (!nodeFS) {
            return -1;
          }
          // Cap at time.maxFileSize+1 so /dev/zero and other unbounded
          // files cannot hang the host. time.readFile treats a payload
          // larger than 10 MiB as "is too large".
          const limit = (10 << 20) + 1;
          let fd;
          try {
            fd = nodeFS.openSync(path, "r");
            const st = nodeFS.fstatSync(fd);
            let want = limit;
            if (st.isFile()) {
              want = st.size > limit ? limit : Number(st.size) || 0;
            }
            const buf = Buffer.alloc(want);
            let off = 0;
            while (off < want) {
              const got = nodeFS.readSync(fd, buf, off, want - off, null);
              if (got <= 0) break;
              off += got;
            }
            let length = off;
            if (st.isFile() && st.size > limit) length = limit;
            else if (!st.isFile() && off === limit) length = limit;
            const cap = max >>> 0;
            const n = length < cap ? length : cap;
            if (n > 0) {
              new Uint8Array(mem.buffer, outPtr >>> 0, n).set(buf.subarray(0, n));
            }
            return length | 0;
          } catch {
            return -1;
          } finally {
            if (fd !== undefined) {
              try {
                nodeFS.closeSync(fd);
              } catch {
                // ignore close errors on the query/copy path
              }
            }
          }
        };
        break;
      case "runtime.zoneDump":
        // zoneDump(namePtr, nameLen, year, outPtr, max) → byte length, or -1.
        // max=0 queries length. Empty name dumps the local zone for that UTC year.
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
        // getEnv(keyPtr, keyLen, outPtr, max) → value byte length, or -1 if
        // absent. Key/value UTF-8 live in linear memory (docs/design/07).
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
          // Query (max=0) and copy must observe the same directory: mkdtemp
          // creates a new name on every call.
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
        // name null/undefined → invoke obj as a function; else obj[name](...).
        // argc selects the first 0..3 of a0,a1,a2 (fixed-arity ABI).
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
        // id → JS function that calls export _jsCallback(id, this, args)
        // (docs/design/07). Reentrant when invoked from inside a go.* import;
        // otherwise a fresh promising turn (DOM events, setTimeout, etc.).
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
        // kind: 0=undefined 1=null 2=bool 3=number 4=string(ptr,len) 5=globalThis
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
        // Suspending: settle Promise.resolve(p). Returns [ok, result];
        // ok=0 and result=error string on rejection.
        fn = async (p) => {
          try {
            return [1, await Promise.resolve(p)];
          } catch (e) {
            return [0, e == null ? "error" : String(e)];
          }
        };
        break;
      case "js.stringCopy":
        // Copy JS string (or String(v)) UTF-8 into linear memory at ptr up to
        // max bytes; return full byte length (max=0 queries length).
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
        // Match syscall/js.Type constants.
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
              return 6; // object
          }
        };
        break;
      case "js.equal":
        fn = (a, b) => (a === b ? 1 : 0);
        break;
      case "js.httpGet":
        // Suspending helper: perform fetch entirely on the host so undici
        // is not started from inside a non-suspending Wasm import (JSPI).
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

  // Always wrap run (JSPI required, no opt-out).
  const call = WebAssembly.promising(run);

  try {
    const result = call();
    if (result && typeof result.then === "function") {
      // Microtask reaction: exit before any spawn macrotask (04, 07).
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
  if (isNode() && !/^(https?|file|blob):/i.test(source)) {
    await ensureNode();
    return nodeFS.readFileSync(source);
  }
  const res = await fetch(source);
  if (!res.ok) {
    throw new Error(`wasmgc.js: fetch ${source} failed: ${res.status}`);
  }
  return new Uint8Array(await res.arrayBuffer());
}

// runWasm instantiates from a URL, Response, or bytes and resolves with the
// exit code. It does not call process.exit unless opts.exitProcess is true.
// Browser callers should pass stdout/stderr callbacks.
async function runWasm(source, opts = {}) {
  requireJSPI();
  await ensureNode();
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

async function main() {
  await ensureNode();
  const { wasmPath, programArgs } = parseArgs(process.argv);
  const wasmBytes = nodeFS.readFileSync(wasmPath);
  const module = await WebAssembly.compile(wasmBytes);

  const opts = { programArgs, exitProcess: true };
  const importObject = buildImports(module, opts);

  // instantiate(Module) resolves to an Instance; instantiate(bytes) resolves
  // to { module, instance }. We already compiled, so take the Instance.
  const instance = await WebAssembly.instantiate(module, importObject);
  await runInstance(instance, opts);
}

function isCLI() {
  if (!isNode() || !process.argv[1] || !nodeURL || !nodePath) return false;
  try {
    const self = nodeURL.fileURLToPath(import.meta.url);
    return nodePath.resolve(process.argv[1]) === self;
  } catch {
    return false;
  }
}

if (isCLI()) {
  main().catch((err) => {
    console.error(err);
    process.exit(1);
  });
}

export {
  buildImports,
  createScheduler,
  main,
  runInstance,
  runWasm,
  zoneYearText,
  SUSPENDING_IMPORTS,
};

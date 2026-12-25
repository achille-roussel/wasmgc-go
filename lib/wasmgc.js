#!/usr/bin/env node
// Node/CLI host glue for wasmgc-go. Imports the browser runtime and installs
// Node fs/os shims. See docs/design/07-host-and-js.md.
//
// Usage: node lib/wasmgc.js [wasm-path] [-- args…]

import fs from "node:fs";
import path from "node:path";
import url from "node:url";
import os from "node:os";

import {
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
} from "./wasmgc-browser.js";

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

function installNodeHost() {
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
      try {
        const fd = fs.openSync(String(pathName), flags | 0, perm | 0);
        return { ok: true, value: fd | 0 };
      } catch (e) {
        return errnoResult(e);
      }
    },
    close(fd) {
      try {
        fs.closeSync(fd | 0);
        return { ok: true };
      } catch (e) {
        return errnoResult(e);
      }
    },
    read(fd, n, pos) {
      try {
        const len = n | 0;
        const buf = Buffer.alloc(len);
        const position = pos < 0 ? null : pos;
        const got = fs.readSync(fd | 0, buf, 0, len, position);
        return { ok: true, n: got | 0, bytes: new Uint8Array(buf.subarray(0, got)) };
      } catch (e) {
        return errnoResult(e);
      }
    },
    write(fd, bytes, pos) {
      try {
        const src = bytes instanceof Uint8Array ? bytes : new Uint8Array(bytes || []);
        const position = pos < 0 ? null : pos;
        const n = fs.writeSync(fd | 0, src, 0, src.length, position);
        return { ok: true, n: n | 0 };
      } catch (e) {
        return errnoResult(e);
      }
    },
    fstat(fd) {
      try {
        const st = fs.fstatSync(fd | 0);
        return { ok: true, value: statPayload(st, "") };
      } catch (e) {
        return errnoResult(e);
      }
    },
    stat(pathName, follow) {
      try {
        const st = follow ? fs.statSync(String(pathName)) : fs.lstatSync(String(pathName));
        return { ok: true, value: statPayload(st, String(pathName)) };
      } catch (e) {
        return errnoResult(e);
      }
    },
    readdir(pathName) {
      try {
        const names = fs.readdirSync(String(pathName));
        names.sort();
        const out = [];
        for (const name of names) {
          const child = String(pathName).replace(/\/+$/, "") + "/" + name;
          let st;
          try {
            st = fs.lstatSync(child);
          } catch (e) {
            if (e && e.code === "ENOENT") continue;
            return errnoResult(e);
          }
          out.push(statPayload(st, name));
        }
        return { ok: true, value: out };
      } catch (e) {
        return errnoResult(e);
      }
    },
    mkdir(pathName, perm) {
      try {
        fs.mkdirSync(String(pathName), perm | 0);
        return { ok: true };
      } catch (e) {
        return errnoResult(e);
      }
    },
    mkdirAll(pathName, perm) {
      try {
        fs.mkdirSync(String(pathName), { recursive: true, mode: perm | 0 });
        return { ok: true };
      } catch (e) {
        return errnoResult(e);
      }
    },
    remove(pathName) {
      try {
        fs.unlinkSync(String(pathName));
        return { ok: true };
      } catch (e) {
        if (e && e.code === "EISDIR") {
          try {
            fs.rmdirSync(String(pathName));
            return { ok: true };
          } catch (e2) {
            return errnoResult(e2);
          }
        }
        if (e && (e.code === "EPERM" || e.code === "EISDIR")) {
          try {
            fs.rmdirSync(String(pathName));
            return { ok: true };
          } catch (e2) {
            return errnoResult(e2);
          }
        }
        return errnoResult(e);
      }
    },
    removeAll(pathName) {
      try {
        fs.rmSync(String(pathName), { recursive: true, force: true });
        return { ok: true };
      } catch (e) {
        return errnoResult(e);
      }
    },
    rename(from, to) {
      try {
        fs.renameSync(String(from), String(to));
        return { ok: true };
      } catch (e) {
        return errnoResult(e);
      }
    },
    getcwd() {
      try {
        return { ok: true, value: process.cwd() };
      } catch (e) {
        return errnoResult(e);
      }
    },
    chdir(pathName) {
      try {
        process.chdir(String(pathName));
        return { ok: true };
      } catch (e) {
        return errnoResult(e);
      }
    },
    tmpdir() {
      try {
        if (typeof os.tmpdir === "function") {
          return { ok: true, value: os.tmpdir() };
        }
        if (process.env && process.env.TMPDIR) {
          return { ok: true, value: process.env.TMPDIR };
        }
        return { ok: true, value: "/tmp" };
      } catch (e) {
        return errnoResult(e);
      }
    },
    mkdtemp(dir, pattern) {
      try {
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
          const pathName = !baseDir ? name : (baseDir.endsWith("/") ? baseDir + name : baseDir + "/" + name);
          try {
            fs.mkdirSync(pathName, 0o700);
            return { ok: true, value: pathName };
          } catch (e) {
            if (!e || e.code !== "EEXIST") return errnoResult(e);
          }
        }
        return { ok: false, code: "EEXIST", message: "mkdirtemp: exhausted names" };
      } catch (e) {
        return errnoResult(e);
      }
    },
    mktemp(dir, pattern) {
      try {
        for (let i = 0; i < 10000; i++) {
          const pathName = tempPrefix(String(dir), String(pattern || "tmp"));
          try {
            const fd = fs.openSync(pathName, "wx", 0o600);
            return { ok: true, path: pathName, fd: fd | 0 };
          } catch (e) {
            if (!e || e.code !== "EEXIST") return errnoResult(e);
          }
        }
        return { ok: false, code: "EEXIST", message: "createtemp: exhausted names" };
      } catch (e) {
        return errnoResult(e);
      }
    },
    readlink(pathName) {
      try {
        return { ok: true, value: fs.readlinkSync(String(pathName)) };
      } catch (e) {
        return errnoResult(e);
      }
    },
    stdinRead(n) {
      const len = n | 0;
      return new Promise((resolve) => {
        const buf = Buffer.alloc(len);
        fs.read(0, buf, 0, len, null, (err, bytesRead) => {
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
    },
    writeStdout(fd, bytes) {
      fs.writeSync(fd === 2 ? 2 : 1, bytes);
    },
    readFileBytes(pathName, limit) {
      let fd;
      try {
        fd = fs.openSync(pathName, "r");
        const st = fs.fstatSync(fd);
        let want = limit;
        if (st.isFile()) {
          want = st.size > limit ? limit : Number(st.size) || 0;
        }
        const buf = Buffer.alloc(want);
        let off = 0;
        while (off < want) {
          const got = fs.readSync(fd, buf, off, want - off, null);
          if (got <= 0) break;
          off += got;
        }
        let length = off;
        if (st.isFile() && st.size > limit) length = limit;
        else if (!st.isFile() && off === limit) length = limit;
        return new Uint8Array(buf.subarray(0, length));
      } finally {
        if (fd !== undefined) {
          try {
            fs.closeSync(fd);
          } catch {
            // ignore
          }
        }
      }
    },
    readWasmFile(pathName) {
      return fs.readFileSync(pathName);
    },
  };
  globalThis.__wasmgcHost = host;
}

setHostInstaller(installNodeHost);
installNodeHost();

function parseArgs(argv) {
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
    const dir = path.dirname(url.fileURLToPath(import.meta.url));
    const m0 = path.resolve(dir, "..", "testdata", "m0", "empty.wasm");
    const sibling = path.resolve(dir, "prog.wasm");
    try {
      fs.readFileSync(m0);
      wasmPath = m0;
    } catch {
      wasmPath = sibling;
    }
  }
  return { wasmPath: path.resolve(wasmPath), programArgs };
}

async function main() {
  const { wasmPath, programArgs } = parseArgs(process.argv);
  const wasmBytes = fs.readFileSync(wasmPath);
  const module = await WebAssembly.compile(wasmBytes);

  const opts = { programArgs, exitProcess: true };
  const importObject = buildImports(module, opts);

  const instance = await WebAssembly.instantiate(module, importObject);
  await runInstance(instance, opts);
}

function isCLI() {
  if (!isNode() || !process.argv[1]) return false;
  try {
    const self = url.fileURLToPath(import.meta.url);
    return path.resolve(process.argv[1]) === self;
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

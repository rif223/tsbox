//! tsbox-js (quickjs-wasm): runs tsbox-js.wasm (QuickJS-ng + tsbox host layer, wasm32-wasip1) AOT-compiled
//! as tsbox-js.cwasm in an embedded wasmtime. No WASI crate: the few preview1 functions the guest needs are
//! implemented here, restricted to fd 0 (read), fd 1/2 (write), clocks, random, poll and exit. No preopens,
//! no environment, no sockets, no files. Every other WASI import returns ENOSYS.
//!
//!   tsbox-js [--heap-mib N] [--stack-kib N] [--timer-res-us N] [--max-block-ms N] <artifact.js> <sid> [<params>]
//!   tsbox-js --idle-ms N
//!
//! Memory: a ResourceLimiter caps the linear memory at heap + 64 MiB (the guest's own allocator enforces the
//! heap limit itself and prints "Reached heap limit"). CPU: with --max-block-ms a ticker thread advances the
//! epoch every 10 ms and the deadline callback traps when the guest's event loop has not turned for that long.
mod engine_config;

use std::io::Write;
use std::sync::atomic::{AtomicU64, Ordering};
use std::sync::Arc;
use std::time::{Duration, Instant};
use wasmtime::{Caller, Engine, Extern, Linker, Memory, Module, Store, StoreLimits, StoreLimitsBuilder, UpdateDeadline, Val};

const WASI: &str = "wasi_snapshot_preview1";
const E_SUCCESS: i32 = 0;
const E_AGAIN: i32 = 6;
const E_BADF: i32 = 8;
const E_FAULT: i32 = 21;
const E_INVAL: i32 = 28;
const E_IO: i32 = 29;
const E_NOSYS: i32 = 52;
const E_NOTSUP: i32 = 58;
const E_SPIPE: i32 = 70;
const MAX_ARTIFACT: u64 = 256 << 20;

struct Ctx {
    limits: StoreLimits,
    memory: Option<Memory>,
    args: Vec<Vec<u8>>,
    artifact: Vec<u8>,
    progress: Arc<AtomicU64>,
    t0: Instant,
}

fn die(msg: &str, code: i32) -> ! {
    let _ = std::io::stderr().write_all(format!("tsbox-js: {msg}\n").as_bytes());
    std::process::exit(code)
}

fn usage() -> ! {
    die("usage: tsbox-js [--heap-mib N] [--stack-kib N] [--timer-res-us N] [--max-block-ms N] <artifact.js> <sid> [<params>] | --idle-ms N", 2)
}

// ------------------------------------------------------------------ guest memory helpers (bounds-checked)
fn mem<'a>(c: &'a mut Caller<'_, Ctx>) -> &'a mut [u8] {
    let m = c.data().memory.expect("memory");
    m.data_mut(c)
}
fn range(m: &[u8], ptr: i32, len: u64) -> Option<std::ops::Range<usize>> {
    let s = ptr as u32 as u64;
    let e = s.checked_add(len)?;
    if e <= m.len() as u64 {
        Some(s as usize..e as usize)
    } else {
        None
    }
}
fn rd_u32(m: &[u8], ptr: u64) -> Option<u32> {
    let p = usize::try_from(ptr).ok()?;
    Some(u32::from_le_bytes(m.get(p..p.checked_add(4)?)?.try_into().ok()?))
}
fn rd_u64(m: &[u8], ptr: u64) -> Option<u64> {
    let p = usize::try_from(ptr).ok()?;
    Some(u64::from_le_bytes(m.get(p..p.checked_add(8)?)?.try_into().ok()?))
}
fn wr(m: &mut [u8], ptr: u64, b: &[u8]) -> bool {
    let Ok(p) = usize::try_from(ptr) else { return false };
    match p.checked_add(b.len()).and_then(|e| m.get_mut(p..e)) {
        Some(d) => {
            d.copy_from_slice(b);
            true
        }
        None => false,
    }
}
/// iovec list -> ranges inside guest memory
fn iovs(m: &[u8], iovs: i32, n: i32) -> Option<Vec<std::ops::Range<usize>>> {
    if n < 0 || n > 1024 {
        return None;
    }
    let mut out = Vec::with_capacity(n as usize);
    for i in 0..n as u64 {
        let base = iovs as u32 as u64 + i * 8;
        let p = rd_u32(m, base)?;
        let l = rd_u32(m, base + 4)?;
        out.push(range(m, p as i32, l as u64)?);
    }
    Some(out)
}

fn write_all_fd(fd: i32, mut b: &[u8]) -> bool {
    while !b.is_empty() {
        let w = unsafe { libc::write(fd, b.as_ptr().cast(), b.len()) };
        if w < 0 {
            let e = std::io::Error::last_os_error().raw_os_error().unwrap_or(0);
            if e == libc::EINTR {
                continue;
            }
            if e == libc::EAGAIN {
                let mut p = libc::pollfd { fd, events: libc::POLLOUT, revents: 0 };
                unsafe { libc::poll(&mut p, 1, -1) };
                continue;
            }
            return false;
        }
        b = &b[w as usize..];
    }
    true
}

fn now_ns(clock: libc::clockid_t) -> u64 {
    let mut ts = libc::timespec { tv_sec: 0, tv_nsec: 0 };
    unsafe { libc::clock_gettime(clock, &mut ts) };
    ts.tv_sec as u64 * 1_000_000_000 + ts.tv_nsec as u64
}

fn clock_of(id: i32) -> Option<libc::clockid_t> {
    match id {
        0 => Some(libc::CLOCK_REALTIME),
        1 => Some(libc::CLOCK_MONOTONIC),
        2 => Some(libc::CLOCK_PROCESS_CPUTIME_ID),
        3 => Some(libc::CLOCK_THREAD_CPUTIME_ID),
        _ => None,
    }
}

fn fill_random(b: &mut [u8]) -> bool {
    let mut off = 0;
    while off < b.len() {
        let r = unsafe { libc::getrandom(b[off..].as_mut_ptr().cast(), b.len() - off, 0) };
        if r < 0 {
            if std::io::Error::last_os_error().raw_os_error() == Some(libc::EINTR) {
                continue;
            }
            return false;
        }
        off += r as usize;
    }
    true
}

// ------------------------------------------------------------------ WASI preview1 subset
fn add_wasi(l: &mut Linker<Ctx>) -> wasmtime::Result<()> {
    l.func_wrap(WASI, "args_sizes_get", |mut c: Caller<'_, Ctx>, argc: i32, size: i32| -> i32 {
        let n = c.data().args.len() as u32;
        let s: u32 = c.data().args.iter().map(|a| a.len() as u32 + 1).sum();
        let m = mem(&mut c);
        if wr(m, argc as u32 as u64, &n.to_le_bytes()) && wr(m, size as u32 as u64, &s.to_le_bytes()) { E_SUCCESS } else { E_FAULT }
    })?;
    l.func_wrap(WASI, "args_get", |mut c: Caller<'_, Ctx>, argv: i32, buf: i32| -> i32 {
        let args = std::mem::take(&mut c.data_mut().args);
        let m = mem(&mut c);
        let mut off = buf as u32 as u64;
        let mut ok = true;
        for (i, a) in args.iter().enumerate() {
            ok &= wr(m, argv as u32 as u64 + 4 * i as u64, &(off as u32).to_le_bytes());
            ok &= wr(m, off, a) && wr(m, off + a.len() as u64, &[0]);
            off += a.len() as u64 + 1;
        }
        c.data_mut().args = args;
        if ok { E_SUCCESS } else { E_FAULT }
    })?;
    l.func_wrap(WASI, "environ_sizes_get", |mut c: Caller<'_, Ctx>, n: i32, s: i32| -> i32 {
        let m = mem(&mut c);
        if wr(m, n as u32 as u64, &0u32.to_le_bytes()) && wr(m, s as u32 as u64, &0u32.to_le_bytes()) { E_SUCCESS } else { E_FAULT }
    })?;
    l.func_wrap(WASI, "environ_get", |_c: Caller<'_, Ctx>, _a: i32, _b: i32| -> i32 { E_SUCCESS })?;
    l.func_wrap(WASI, "clock_res_get", |mut c: Caller<'_, Ctx>, id: i32, out: i32| -> i32 {
        if clock_of(id).is_none() {
            return E_INVAL;
        }
        if wr(mem(&mut c), out as u32 as u64, &1000u64.to_le_bytes()) { E_SUCCESS } else { E_FAULT }
    })?;
    l.func_wrap(WASI, "clock_time_get", |mut c: Caller<'_, Ctx>, id: i32, _prec: i64, out: i32| -> i32 {
        let Some(clk) = clock_of(id) else { return E_INVAL };
        let t = now_ns(clk);
        if wr(mem(&mut c), out as u32 as u64, &t.to_le_bytes()) { E_SUCCESS } else { E_FAULT }
    })?;
    l.func_wrap(WASI, "fd_write", |mut c: Caller<'_, Ctx>, fd: i32, iv: i32, n: i32, nw: i32| -> i32 {
        if fd != 1 && fd != 2 {
            return E_BADF;
        }
        let m = mem(&mut c);
        let Some(rs) = iovs(m, iv, n) else { return E_FAULT };
        let mut total: u64 = 0;
        for r in rs {
            total += r.len() as u64;
            if !write_all_fd(fd, &m[r]) {
                return E_IO;
            }
        }
        if wr(m, nw as u32 as u64, &(total as u32).to_le_bytes()) { E_SUCCESS } else { E_FAULT }
    })?;
    l.func_wrap(WASI, "fd_read", |mut c: Caller<'_, Ctx>, fd: i32, iv: i32, n: i32, nr: i32| -> i32 {
        if fd != 0 {
            return E_BADF;
        }
        let m = mem(&mut c);
        let Some(rs) = iovs(m, iv, n) else { return E_FAULT };
        let Some(r) = rs.into_iter().find(|r| !r.is_empty()) else {
            return if wr(m, nr as u32 as u64, &0u32.to_le_bytes()) { E_SUCCESS } else { E_FAULT };
        };
        let dst = &mut m[r];
        let got = loop {
            let x = unsafe { libc::read(0, dst.as_mut_ptr().cast(), dst.len()) };
            if x < 0 {
                match std::io::Error::last_os_error().raw_os_error() {
                    Some(libc::EINTR) => continue,
                    Some(libc::EAGAIN) => return E_AGAIN,
                    _ => return E_IO,
                }
            }
            break x as u32;
        };
        if wr(m, nr as u32 as u64, &got.to_le_bytes()) { E_SUCCESS } else { E_FAULT }
    })?;
    l.func_wrap(WASI, "fd_close", |_c: Caller<'_, Ctx>, fd: i32| -> i32 { if (0..=2).contains(&fd) { E_SUCCESS } else { E_BADF } })?;
    l.func_wrap(WASI, "fd_fdstat_get", |mut c: Caller<'_, Ctx>, fd: i32, out: i32| -> i32 {
        if !(0..=2).contains(&fd) {
            return E_BADF;
        }
        // filetype 2 = character device (stdio is not line-buffered by wasi-libc then), rights: read or write
        let mut st = [0u8; 24];
        st[0] = 2;
        let rights: u64 = if fd == 0 { 1 << 1 } else { 1 << 6 };
        st[8..16].copy_from_slice(&(rights | (1 << 27)).to_le_bytes()); // + poll_fd_readwrite
        if wr(mem(&mut c), out as u32 as u64, &st) { E_SUCCESS } else { E_FAULT }
    })?;
    l.func_wrap(WASI, "fd_fdstat_set_flags", |_c: Caller<'_, Ctx>, _fd: i32, _f: i32| -> i32 { E_NOTSUP })?;
    l.func_wrap(WASI, "fd_prestat_get", |_c: Caller<'_, Ctx>, _fd: i32, _out: i32| -> i32 { E_BADF })?;
    l.func_wrap(WASI, "fd_prestat_dir_name", |_c: Caller<'_, Ctx>, _fd: i32, _p: i32, _l: i32| -> i32 { E_BADF })?;
    l.func_wrap(WASI, "fd_seek", |_c: Caller<'_, Ctx>, fd: i32, _o: i64, _w: i32, _out: i32| -> i32 {
        if (0..=2).contains(&fd) { E_SPIPE } else { E_BADF }
    })?;
    l.func_wrap(WASI, "random_get", |mut c: Caller<'_, Ctx>, buf: i32, len: i32| -> i32 {
        let m = mem(&mut c);
        let Some(r) = range(m, buf, len as u32 as u64) else { return E_FAULT };
        if fill_random(&mut m[r]) { E_SUCCESS } else { E_IO }
    })?;
    l.func_wrap(WASI, "sched_yield", |_c: Caller<'_, Ctx>| -> i32 { E_SUCCESS })?;
    l.func_wrap(WASI, "proc_exit", |_c: Caller<'_, Ctx>, code: i32| -> () {
        let _ = std::io::stdout().flush();
        std::process::exit(code & 0xff)
    })?;
    l.func_wrap(WASI, "poll_oneoff", poll_oneoff)?;
    Ok(())
}

/// poll_oneoff: clock subscriptions become the poll timeout; fd_read on 0 and fd_write on 1/2 map to poll(2).
fn poll_oneoff(mut c: Caller<'_, Ctx>, inp: i32, out: i32, nsubs: i32, nev: i32) -> i32 {
    if nsubs <= 0 || nsubs > 64 {
        return E_INVAL;
    }
    struct Sub {
        ud: u64,
        tag: u8,
        fd: i32,
        deadline: u64, // monotonic ns (clock subs)
    }
    let m = mem(&mut c);
    let mut subs = Vec::with_capacity(nsubs as usize);
    let now = now_ns(libc::CLOCK_MONOTONIC);
    for i in 0..nsubs as u64 {
        let b = inp as u32 as u64 + i * 48;
        let (Some(ud), Some(tagw)) = (rd_u64(m, b), rd_u32(m, b + 8)) else { return E_FAULT };
        let tag = (tagw & 0xff) as u8;
        match tag {
            0 => {
                let (Some(id), Some(timeout), Some(flags)) = (rd_u32(m, b + 16), rd_u64(m, b + 24), rd_u32(m, b + 40)) else { return E_FAULT };
                let deadline = if flags & 1 != 0 {
                    // absolute: translate from the subscription's clock to monotonic
                    let Some(clk) = clock_of(id as i32) else { return E_INVAL };
                    let cur = now_ns(clk);
                    now.saturating_add(timeout.saturating_sub(cur))
                } else {
                    now.saturating_add(timeout)
                };
                subs.push(Sub { ud, tag, fd: -1, deadline });
            }
            1 | 2 => {
                let Some(fd) = rd_u32(m, b + 16) else { return E_FAULT };
                subs.push(Sub { ud, tag, fd: fd as i32, deadline: 0 });
            }
            _ => return E_INVAL,
        }
    }
    let mut events: Vec<[u8; 32]> = Vec::new();
    let ev = |ud: u64, err: u16, ty: u8, nbytes: u64, hup: bool| {
        let mut e = [0u8; 32];
        e[0..8].copy_from_slice(&ud.to_le_bytes());
        e[8..10].copy_from_slice(&err.to_le_bytes());
        e[10] = ty;
        e[16..24].copy_from_slice(&nbytes.to_le_bytes());
        e[24..26].copy_from_slice(&(hup as u16).to_le_bytes());
        e
    };
    let mut pfds = Vec::new();
    let mut pidx = Vec::new();
    for (i, s) in subs.iter().enumerate() {
        if s.tag == 0 {
            continue;
        }
        let ok = (s.tag == 1 && s.fd == 0) || (s.tag == 2 && (s.fd == 1 || s.fd == 2));
        if !ok {
            events.push(ev(s.ud, E_BADF as u16, s.tag, 0, false));
            continue;
        }
        pfds.push(libc::pollfd { fd: s.fd, events: if s.tag == 1 { libc::POLLIN } else { libc::POLLOUT }, revents: 0 });
        pidx.push(i);
    }
    if events.is_empty() {
        let min_deadline = subs.iter().filter(|s| s.tag == 0).map(|s| s.deadline).min();
        loop {
            let ts = min_deadline.map(|d| {
                let left = d.saturating_sub(now_ns(libc::CLOCK_MONOTONIC));
                libc::timespec { tv_sec: (left / 1_000_000_000) as libc::time_t, tv_nsec: (left % 1_000_000_000) as libc::c_long }
            });
            let r = unsafe {
                libc::ppoll(pfds.as_mut_ptr(), pfds.len() as libc::nfds_t, ts.as_ref().map_or(std::ptr::null(), |t| t as *const _), std::ptr::null())
            };
            if r < 0 {
                if std::io::Error::last_os_error().raw_os_error() == Some(libc::EINTR) {
                    continue;
                }
                return E_IO;
            }
            break;
        }
        for (k, p) in pfds.iter().enumerate() {
            if p.revents != 0 {
                let s = &subs[pidx[k]];
                let hup = p.revents & libc::POLLHUP != 0;
                let err = if p.revents & libc::POLLNVAL != 0 { E_BADF as u16 } else { 0 };
                events.push(ev(s.ud, err, s.tag, 1, hup));
            }
        }
        let t = now_ns(libc::CLOCK_MONOTONIC);
        for s in subs.iter().filter(|s| s.tag == 0) {
            if s.deadline <= t {
                events.push(ev(s.ud, 0, 0, 0, false));
            }
        }
        if events.is_empty() {
            // ppoll returned early without a ready fd (signal etc.): report the earliest clock
            if let Some(s) = subs.iter().filter(|s| s.tag == 0).min_by_key(|s| s.deadline) {
                events.push(ev(s.ud, 0, 0, 0, false));
            }
        }
    }
    let m = mem(&mut c);
    for (i, e) in events.iter().enumerate().take(nsubs as usize) {
        if !wr(m, out as u32 as u64 + 32 * i as u64, e) {
            return E_FAULT;
        }
    }
    if wr(m, nev as u32 as u64, &(events.len().min(nsubs as usize) as u32).to_le_bytes()) { E_SUCCESS } else { E_FAULT }
}

fn add_tsbox(l: &mut Linker<Ctx>) -> wasmtime::Result<()> {
    l.func_wrap("tsbox", "artifact_size", |c: Caller<'_, Ctx>| -> i32 { c.data().artifact.len() as i32 })?;
    l.func_wrap("tsbox", "artifact_read", |mut c: Caller<'_, Ctx>, buf: i32, len: i32| -> i32 {
        let art = std::mem::take(&mut c.data_mut().artifact);
        let n = (len as u32 as usize).min(art.len());
        let ok = wr(mem(&mut c), buf as u32 as u64, &art[..n]);
        c.data_mut().artifact = art;
        if ok { n as i32 } else { -1 }
    })?;
    l.func_wrap("tsbox", "progress", |c: Caller<'_, Ctx>| {
        let t = c.data().t0.elapsed().as_millis() as u64;
        c.data().progress.store(t, Ordering::Relaxed);
    })?;
    Ok(())
}

fn main() {
    let argv: Vec<String> = std::env::args().collect();
    // parse like the guest (tsbox-js.c) to find the artifact and the limits
    let (mut heap_mib, mut max_block_ms, mut idle) = (512u64, 0u64, false);
    let mut i = 1;
    while i < argv.len() && argv[i].starts_with("--") {
        let a = argv[i].as_str();
        if a == "--" {
            i += 1;
            break;
        }
        if a == "--version" {
            println!("tsbox-js (quickjs-wasm launcher {}, wasmtime {})", env!("CARGO_PKG_VERSION"), option_env!("TSBOX_WASMTIME_VERSION").unwrap_or("?"));
            return;
        }
        let v: u64 = argv.get(i + 1).and_then(|s| s.parse().ok()).unwrap_or_else(|| usage());
        match a {
            "--heap-mib" => heap_mib = v.max(8),
            "--max-block-ms" => max_block_ms = v,
            "--idle-ms" => idle = true,
            "--stack-kib" | "--timer-res-us" => {}
            _ => usage(),
        }
        i += 2;
    }
    let mut artifact = Vec::new();
    if !idle {
        let Some(path) = argv.get(i) else { usage() };
        match std::fs::metadata(path) {
            Ok(md) if md.len() <= MAX_ARTIFACT => {}
            Ok(_) => die("artifact too large", 66),
            Err(e) => die(&format!("cannot read the artifact: {e}"), 66),
        }
        artifact = std::fs::read(path).unwrap_or_else(|e| die(&format!("cannot read the artifact: {e}"), 66));
    }

    let engine = Engine::new(&engine_config::base_config()).unwrap_or_else(|e| die(&format!("engine: {e}"), 70));
    let exe = std::env::current_exe().unwrap_or_else(|e| die(&format!("current_exe: {e}"), 70));
    let cwasm = exe.with_extension("cwasm");
    // SAFETY: the .cwasm is produced by our own build (aot) with the same wasmtime version and config and is
    // installed read-only next to the launcher; script code cannot change it.
    let module = unsafe { Module::deserialize_file(&engine, &cwasm) }.unwrap_or_else(|e| die(&format!("loading {}: {e}", cwasm.display()), 70));

    let progress = Arc::new(AtomicU64::new(0));
    let limits = StoreLimitsBuilder::new()
        .memory_size(((heap_mib + 64) << 20) as usize)
        .memories(1)
        .instances(1)
        .tables(8)
        .table_elements(1 << 20)
        .build();
    let mut args: Vec<Vec<u8>> = vec![b"tsbox-js".to_vec()];
    args.extend(argv[1..].iter().map(|s| s.as_bytes().to_vec()));
    let ctx = Ctx { limits, memory: None, args, artifact, progress: progress.clone(), t0: Instant::now() };
    let mut store = Store::new(&engine, ctx);
    store.limiter(|c| &mut c.limits);

    if max_block_ms > 0 {
        let eng = engine.clone();
        std::thread::Builder::new()
            .name("epoch".into())
            .stack_size(64 << 10)
            .spawn(move || loop {
                std::thread::sleep(Duration::from_millis(10));
                eng.increment_epoch();
            })
            .unwrap_or_else(|e| die(&format!("thread: {e}"), 70));
        store.set_epoch_deadline(1);
        store.epoch_deadline_callback(move |c| {
            let now = c.data().t0.elapsed().as_millis() as u64;
            if now.saturating_sub(c.data().progress.load(Ordering::Relaxed)) > max_block_ms {
                let _ = std::io::stderr().write_all(b"tsbox-js: event loop blocked longer than --max-block-ms (epoch)\n");
                std::process::exit(1);
            }
            Ok(UpdateDeadline::Continue(1))
        });
    } else {
        store.set_epoch_deadline(u64::MAX / 2);
    }

    let mut linker: Linker<Ctx> = Linker::new(&engine);
    add_wasi(&mut linker).unwrap_or_else(|e| die(&format!("linker: {e}"), 70));
    add_tsbox(&mut linker).unwrap_or_else(|e| die(&format!("linker: {e}"), 70));
    // every other import: WASI ones answer ENOSYS, anything else traps
    for imp in module.imports() {
        if imp.module() == WASI && linker.get(&mut store, WASI, imp.name()).is_err() {
            if let wasmtime::ExternType::Func(ft) = imp.ty() {
                let nres = ft.results().len();
                linker
                    .func_new(WASI, imp.name(), ft.clone(), move |_c, _p, r| {
                        if nres == 1 {
                            r[0] = Val::I32(E_NOSYS);
                        }
                        Ok(())
                    })
                    .unwrap_or_else(|e| die(&format!("linker: {e}"), 70));
            }
        }
    }
    linker.define_unknown_imports_as_traps(&module).unwrap_or_else(|e| die(&format!("linker: {e}"), 70));
    let inst = linker.instantiate(&mut store, &module).unwrap_or_else(|e| die(&format!("instantiate: {e}"), 70));
    let Some(Extern::Memory(memory)) = inst.get_export(&mut store, "memory") else { die("no memory export", 70) };
    store.data_mut().memory = Some(memory);
    let start = inst.get_typed_func::<(), ()>(&mut store, "_start").unwrap_or_else(|e| die(&format!("_start: {e}"), 70));
    // the guest runs on its own thread with a 64 MiB stack (reserved, committed on use): see engine_config.rs.
    // The main thread only waits. proc_exit ends the whole process from that thread.
    let res = std::thread::Builder::new()
        .name("guest".into())
        .stack_size(engine_config::WASM_THREAD_STACK)
        .spawn(move || start.call(&mut store, ()))
        .unwrap_or_else(|e| die(&format!("thread: {e}"), 70))
        .join()
        .unwrap_or_else(|_| die("guest thread panicked", 70));
    match res {
        Ok(()) => std::process::exit(0),
        Err(e) => {
            let trap = e.downcast_ref::<wasmtime::Trap>().copied();
            let msg = match trap {
                Some(wasmtime::Trap::StackOverflow) => "wasm stack overflow".to_string(),
                Some(t) => format!("wasm trap: {t}"),
                None => format!("wasm error: {e}"),
            };
            die(&msg, 1)
        }
    }
}

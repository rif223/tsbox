//! tsbox-js: minimal V8 runtime for tsbox (runtime "v8", built jitless with the V8 sandbox, see ../README.md).
//!
//! One thread, one isolate, one ES module (the artifact). Built in: stdin (fd 0, ref/unref),
//! synchronous writes to fd 1 (protocol) and fd 2, timers, exit, heap statistics, randomness,
//! a coarse clock, UTF-8, SHA/HMAC, URL parsing (url crate) and zlib streams. Everything else
//! (Web APIs, inspect, the tsbox host object) is JavaScript in boot.js, kept in a startup snapshot.
//! No file system (except reading the artifact before any script code runs), no network,
//! no processes, no environment, no FFI, no dynamic import, no WebAssembly, no SharedArrayBuffer.

use std::cell::RefCell;
use std::collections::HashMap;
use std::io::Read;
use std::time::{Duration, Instant};

#[cfg(feature = "t262")]
mod t262;

static SNAPSHOT: &[u8] = include_bytes!(concat!(env!("OUT_DIR"), "/snapshot.bin"));
static BOOT_JS: &str = include_str!("boot.js");

/// Exit code when the heap limit is reached (tsbox detects the reason from the stderr line).
const EXIT_HEAP: i32 = 134;
/// Granularity of performance.now() in microseconds (see SECURITY.md).
const CLOCK_RES_US: u64 = 100;
const MAX_ZSTREAMS: usize = 256;

// ------------------------------------------------------------------------------------------ state

struct Timer {
  deadline: Instant,
  interval: Option<Duration>,
  refed: bool,
  seq: u64,
}

enum ZStream {
  Comp(flate2::Compress, bool), // bool: gzip wrapper (header written?)
  Decomp(flate2::Decompress),
  Gz(GzEnc),
  Gunzip(GunzipState),
}

struct GzEnc {
  inner: flate2::Compress,
  crc: flate2::Crc,
  header: bool,
}

struct GunzipState {
  inner: flate2::Decompress,
  header: Vec<u8>,
  header_done: bool,
  trailer: usize,
}

#[derive(Default)]
struct State {
  timers: HashMap<u32, Timer>,
  seq: u64,
  reading: bool,
  read_ref: bool,
  exit_code: i32,
  cb_timer: Option<v8::Global<v8::Function>>,
  cb_stdin: Option<v8::Global<v8::Function>>,
  cb_error: Option<v8::Global<v8::Function>>,
  cb_unload: Option<v8::Global<v8::Function>>,
  rejections: Vec<(v8::Global<v8::Promise>, v8::Global<v8::Value>)>,
  main_promise: Option<v8::Global<v8::Promise>>,
  zs: HashMap<u32, ZStream>,
  next_z: u32,
  clock_secret: u64,
}

thread_local! {
  static ST: RefCell<State> = RefCell::new(State::default());
  static START: Instant = Instant::now();
}

fn st<R>(f: impl FnOnce(&mut State) -> R) -> R {
  ST.with(|s| f(&mut s.borrow_mut()))
}

// ------------------------------------------------------------------------------------ fd helpers

fn write_all_fd(fd: i32, mut b: &[u8]) -> bool {
  while !b.is_empty() {
    let n = unsafe { libc::write(fd, b.as_ptr() as *const _, b.len()) };
    if n < 0 {
      let e = std::io::Error::last_os_error();
      match e.raw_os_error() {
        Some(libc::EINTR) => continue,
        Some(libc::EAGAIN) => {
          let mut p = libc::pollfd { fd, events: libc::POLLOUT, revents: 0 };
          unsafe { libc::poll(&mut p, 1, -1) };
          continue;
        }
        _ => return false,
      }
    }
    b = &b[n as usize..];
  }
  true
}

fn eprint(s: &str) {
  write_all_fd(2, s.as_bytes());
}

fn hard_exit(code: i32) -> ! {
  unsafe { libc::_exit(code) }
}

// --------------------------------------------------------------------------------- v8 helpers

fn throw_type(scope: &mut v8::PinScope, msg: &str) {
  let m = v8::String::new(scope, msg).unwrap();
  let e = v8::Exception::type_error(scope, m);
  scope.throw_exception(e);
}

fn throw_range(scope: &mut v8::PinScope, msg: &str) {
  let m = v8::String::new(scope, msg).unwrap();
  let e = v8::Exception::range_error(scope, m);
  scope.throw_exception(e);
}

/// Copies the bytes of an ArrayBufferView or ArrayBuffer argument.
fn bytes_of(scope: &mut v8::PinScope, v: v8::Local<v8::Value>) -> Option<Vec<u8>> {
  if let Ok(view) = v8::Local::<v8::ArrayBufferView>::try_from(v) {
    let mut out = vec![0u8; view.byte_length()];
    view.copy_contents(&mut out);
    return Some(out);
  }
  if let Ok(ab) = v8::Local::<v8::ArrayBuffer>::try_from(v) {
    let n = ab.byte_length();
    let mut out = vec![0u8; n];
    if let Some(p) = ab.data() {
      unsafe { std::ptr::copy_nonoverlapping(p.as_ptr() as *const u8, out.as_mut_ptr(), n) };
    }
    return Some(out);
  }
  let _ = scope;
  None
}

/// New Uint8Array with a copy of `b` (allocated by V8, inside the sandbox when enabled).
fn new_u8<'s>(scope: &mut v8::PinScope<'s, '_>, b: &[u8]) -> v8::Local<'s, v8::Uint8Array> {
  let ab = v8::ArrayBuffer::new(scope, b.len());
  if !b.is_empty() {
    let p = ab.data().unwrap();
    unsafe { std::ptr::copy_nonoverlapping(b.as_ptr(), p.as_ptr() as *mut u8, b.len()) };
  }
  v8::Uint8Array::new(scope, ab, 0, b.len()).unwrap()
}

fn new_ab<'s>(scope: &mut v8::PinScope<'s, '_>, b: &[u8]) -> v8::Local<'s, v8::ArrayBuffer> {
  let ab = v8::ArrayBuffer::new(scope, b.len());
  if !b.is_empty() {
    let p = ab.data().unwrap();
    unsafe { std::ptr::copy_nonoverlapping(b.as_ptr(), p.as_ptr() as *mut u8, b.len()) };
  }
  ab
}

fn arg_u32(scope: &mut v8::PinScope, a: &v8::FunctionCallbackArguments, i: i32) -> u32 {
  a.get(i).uint32_value(scope).unwrap_or(0)
}

fn arg_f64(scope: &mut v8::PinScope, a: &v8::FunctionCallbackArguments, i: i32) -> f64 {
  a.get(i).number_value(scope).unwrap_or(0.0)
}

fn arg_str(scope: &mut v8::PinScope, a: &v8::FunctionCallbackArguments, i: i32) -> String {
  a.get(i).to_rust_string_lossy(scope)
}

// ------------------------------------------------------------------------------ native functions

fn n_write(scope: &mut v8::PinScope, a: v8::FunctionCallbackArguments, _rv: v8::ReturnValue<v8::Value>) {
  match bytes_of(scope, a.get(0)) {
    Some(b) => {
      if !write_all_fd(1, &b) {
        throw_type(scope, "stdout closed");
      }
    }
    None => throw_type(scope, "expected Uint8Array"),
  }
}

fn n_write_err(scope: &mut v8::PinScope, a: v8::FunctionCallbackArguments, _rv: v8::ReturnValue<v8::Value>) {
  let s = arg_str(scope, &a, 0);
  write_all_fd(2, s.as_bytes());
}

fn n_exit(scope: &mut v8::PinScope, a: v8::FunctionCallbackArguments, _rv: v8::ReturnValue<v8::Value>) {
  let code = a.get(0).int32_value(scope).unwrap_or(1);
  hard_exit(code)
}

fn n_set_exit_code(scope: &mut v8::PinScope, a: v8::FunctionCallbackArguments, _rv: v8::ReturnValue<v8::Value>) {
  let code = a.get(0).int32_value(scope).unwrap_or(0);
  st(|s| s.exit_code = code);
}

fn n_get_exit_code(_scope: &mut v8::PinScope, _a: v8::FunctionCallbackArguments, mut rv: v8::ReturnValue<v8::Value>) {
  rv.set_int32(st(|s| s.exit_code));
}

/// timerStart(id, ms, repeat)
fn n_timer_start(scope: &mut v8::PinScope, a: v8::FunctionCallbackArguments, _rv: v8::ReturnValue<v8::Value>) {
  let id = arg_u32(scope, &a, 0);
  let mut ms = arg_f64(scope, &a, 1);
  if !ms.is_finite() || ms < 0.0 {
    ms = 0.0;
  }
  let ms = ms.min(2_147_483_647.0);
  let repeat = a.get(2).boolean_value(scope);
  let d = Duration::from_micros((ms * 1000.0) as u64);
  st(|s| {
    s.seq += 1;
    let seq = s.seq;
    s.timers.insert(id, Timer {
      deadline: Instant::now() + d,
      interval: if repeat { Some(d.max(Duration::from_millis(1))) } else { None },
      refed: true,
      seq,
    });
  });
}

fn n_timer_cancel(scope: &mut v8::PinScope, a: v8::FunctionCallbackArguments, _rv: v8::ReturnValue<v8::Value>) {
  let id = arg_u32(scope, &a, 0);
  st(|s| s.timers.remove(&id));
}

fn n_timer_ref(scope: &mut v8::PinScope, a: v8::FunctionCallbackArguments, _rv: v8::ReturnValue<v8::Value>) {
  let id = arg_u32(scope, &a, 0);
  let r = a.get(1).boolean_value(scope);
  st(|s| {
    if let Some(t) = s.timers.get_mut(&id) {
      t.refed = r;
    }
  });
}

fn n_read_start(_scope: &mut v8::PinScope, _a: v8::FunctionCallbackArguments, _rv: v8::ReturnValue<v8::Value>) {
  st(|s| {
    s.reading = true;
    s.read_ref = true;
  });
}

fn n_read_ref(scope: &mut v8::PinScope, a: v8::FunctionCallbackArguments, _rv: v8::ReturnValue<v8::Value>) {
  let r = a.get(0).boolean_value(scope);
  st(|s| s.read_ref = r);
}

/// setCallbacks(onTimer(id), onStdin(u8|null), onError(kind, err), onUnload())
fn n_set_callbacks(scope: &mut v8::PinScope, a: v8::FunctionCallbackArguments, _rv: v8::ReturnValue<v8::Value>) {
  let g = |i: i32| -> Option<v8::Global<v8::Function>> {
    v8::Local::<v8::Function>::try_from(a.get(i)).ok().map(|f| v8::Global::new(scope, f))
  };
  let (t, i, e, u) = (g(0), g(1), g(2), g(3));
  st(|s| {
    s.cb_timer = t;
    s.cb_stdin = i;
    s.cb_error = e;
    s.cb_unload = u;
  });
}

fn n_heap_stats(scope: &mut v8::PinScope, _a: v8::FunctionCallbackArguments, mut rv: v8::ReturnValue<v8::Value>) {
  let h = scope.get_heap_statistics();
  let vals = [h.used_heap_size() as f64, h.total_heap_size() as f64, h.external_memory() as f64];
  let arr = v8::Array::new(scope, 3);
  for (i, v) in vals.iter().enumerate() {
    let n = v8::Number::new(scope, *v);
    arr.set_index(scope, i as u32, n.into());
  }
  rv.set(arr.into());
}

/// randomFill(u8): fills an integer typed array in place (crypto.getRandomValues).
fn n_random_fill(scope: &mut v8::PinScope, a: v8::FunctionCallbackArguments, _rv: v8::ReturnValue<v8::Value>) {
  let Ok(view) = v8::Local::<v8::ArrayBufferView>::try_from(a.get(0)) else {
    return throw_type(scope, "expected an integer TypedArray");
  };
  let n = view.byte_length();
  if n > 65536 {
    return throw_range(scope, "QuotaExceededError");
  }
  let mut buf = vec![0u8; n];
  if getrandom::fill(&mut buf).is_err() {
    return throw_type(scope, "no entropy");
  }
  let off = view.byte_offset();
  let Some(ab) = view.buffer(scope) else { return };
  // defensive: never write past the backing store (resizable/detached buffers)
  if off.checked_add(n).is_none_or(|e| e > ab.byte_length()) {
    return throw_type(scope, "view out of bounds");
  }
  if let Some(p) = ab.data() {
    unsafe { std::ptr::copy_nonoverlapping(buf.as_ptr(), (p.as_ptr() as *mut u8).add(off), n) };
  }
}

fn splitmix(mut x: u64) -> u64 {
  x = x.wrapping_add(0x9E3779B97F4A7C15);
  x = (x ^ (x >> 30)).wrapping_mul(0xBF58476D1CE4E5B9);
  x = (x ^ (x >> 27)).wrapping_mul(0x94D049BB133111EB);
  x ^ (x >> 31)
}

/// now(): milliseconds since process start, clamped to CLOCK_RES_US with a per-bucket random
/// threshold (as in Chromium's TimeClamper: monotonic, no stable edge to synchronise on).
fn n_now(_scope: &mut v8::PinScope, _a: v8::FunctionCallbackArguments, mut rv: v8::ReturnValue<v8::Value>) {
  let us = START.with(|s| s.elapsed().as_micros() as u64);
  let secret = st(|s| s.clock_secret);
  let lower = us / CLOCK_RES_US * CLOCK_RES_US;
  let thr = splitmix(lower ^ secret) % CLOCK_RES_US;
  let clamped = if us - lower >= thr { lower + CLOCK_RES_US } else { lower };
  rv.set_double(clamped as f64 / 1000.0);
}

fn n_time_origin(_scope: &mut v8::PinScope, _a: v8::FunctionCallbackArguments, mut rv: v8::ReturnValue<v8::Value>) {
  let since = START.with(|s| s.elapsed());
  let now = std::time::SystemTime::now().duration_since(std::time::UNIX_EPOCH).unwrap_or_default();
  let origin = now.saturating_sub(since);
  rv.set_double((origin.as_millis() as f64).floor());
}

fn n_utf8_encode(scope: &mut v8::PinScope, a: v8::FunctionCallbackArguments, mut rv: v8::ReturnValue<v8::Value>) {
  let s = a.get(0).to_rust_string_lossy(scope);
  let u = new_u8(scope, s.as_bytes());
  rv.set(u.into());
}

/// utf8EncodeInto(str, u8) -> [read (UTF-16 units), written]
fn n_utf8_encode_into(scope: &mut v8::PinScope, a: v8::FunctionCallbackArguments, mut rv: v8::ReturnValue<v8::Value>) {
  let s = a.get(0).to_rust_string_lossy(scope);
  let Ok(view) = v8::Local::<v8::Uint8Array>::try_from(a.get(1)) else {
    return throw_type(scope, "expected Uint8Array");
  };
  let cap = view.byte_length();
  let mut read = 0usize;
  let mut written = 0usize;
  for ch in s.chars() {
    let l = ch.len_utf8();
    if written + l > cap {
      break;
    }
    written += l;
    read += ch.len_utf16();
  }
  let off = view.byte_offset();
  if let Some(ab) = view.buffer(scope) {
    // defensive: never write past the backing store (resizable/detached buffers)
    if off.checked_add(written).is_none_or(|e| e > ab.byte_length()) {
      return throw_type(scope, "view out of bounds");
    }
    if let Some(p) = ab.data() {
      unsafe { std::ptr::copy_nonoverlapping(s.as_ptr(), (p.as_ptr() as *mut u8).add(off), written) };
    }
  }
  let arr = v8::Array::new(scope, 2);
  let r = v8::Number::new(scope, read as f64);
  let w = v8::Number::new(scope, written as f64);
  arr.set_index(scope, 0, r.into());
  arr.set_index(scope, 1, w.into());
  rv.set(arr.into());
}

/// utf8Decode(bytes, fatal) -> string (BOM handling is done in JS)
fn n_utf8_decode(scope: &mut v8::PinScope, a: v8::FunctionCallbackArguments, mut rv: v8::ReturnValue<v8::Value>) {
  let Some(b) = bytes_of(scope, a.get(0)) else { return throw_type(scope, "expected BufferSource") };
  let fatal = a.get(1).boolean_value(scope);
  let s = if fatal {
    match std::str::from_utf8(&b) {
      Ok(s) => std::borrow::Cow::Borrowed(s),
      Err(_) => return throw_type(scope, "The encoded data is not valid."),
    }
  } else {
    String::from_utf8_lossy(&b)
  };
  match v8::String::new(scope, &s) {
    Some(v) => rv.set(v.into()),
    None => throw_range(scope, "string too long"),
  }
}

/// digest(name, data) -> ArrayBuffer
fn n_digest(scope: &mut v8::PinScope, a: v8::FunctionCallbackArguments, mut rv: v8::ReturnValue<v8::Value>) {
  use sha2::Digest;
  let alg = arg_str(scope, &a, 0);
  let Some(d) = bytes_of(scope, a.get(1)) else { return throw_type(scope, "expected BufferSource") };
  let out: Vec<u8> = match alg.as_str() {
    "SHA-1" => sha1::Sha1::digest(&d).to_vec(),
    "SHA-256" => sha2::Sha256::digest(&d).to_vec(),
    "SHA-384" => sha2::Sha384::digest(&d).to_vec(),
    "SHA-512" => sha2::Sha512::digest(&d).to_vec(),
    _ => return throw_type(scope, "Unrecognized algorithm name"),
  };
  let ab = new_ab(scope, &out);
  rv.set(ab.into());
}

/// hmac(hash, key, data) -> ArrayBuffer
fn n_hmac(scope: &mut v8::PinScope, a: v8::FunctionCallbackArguments, mut rv: v8::ReturnValue<v8::Value>) {
  use hmac::Mac;
  let alg = arg_str(scope, &a, 0);
  let (Some(k), Some(d)) = (bytes_of(scope, a.get(1)), bytes_of(scope, a.get(2))) else {
    return throw_type(scope, "expected BufferSource");
  };
  macro_rules! mac {
    ($h:ty) => {{
      let mut m = <hmac::Hmac<$h>>::new_from_slice(&k).unwrap();
      m.update(&d);
      m.finalize().into_bytes().to_vec()
    }};
  }
  let out = match alg.as_str() {
    "SHA-1" => mac!(sha1::Sha1),
    "SHA-256" => mac!(sha2::Sha256),
    "SHA-384" => mac!(sha2::Sha384),
    "SHA-512" => mac!(sha2::Sha512),
    _ => return throw_type(scope, "Unrecognized hash"),
  };
  let ab = new_ab(scope, &out);
  rv.set(ab.into());
}

fn url_parts<'s>(scope: &mut v8::PinScope<'s, '_>, u: &url::Url) -> v8::Local<'s, v8::Value> {
  let port = u.port().map(|p| p.to_string()).unwrap_or_default();
  let host = match (u.host_str(), u.port()) {
    (Some(h), Some(p)) => format!("{h}:{p}"),
    (Some(h), None) => h.to_string(),
    _ => String::new(),
  };
  let search = match u.query() {
    Some(q) if !q.is_empty() => format!("?{q}"),
    _ => String::new(),
  };
  let hash = match u.fragment() {
    Some(f) if !f.is_empty() => format!("#{f}"),
    _ => String::new(),
  };
  let parts = [
    u.as_str().to_string(),
    format!("{}:", u.scheme()),
    u.username().to_string(),
    u.password().unwrap_or("").to_string(),
    host,
    u.host_str().unwrap_or("").to_string(),
    port,
    u.path().to_string(),
    search,
    hash,
    u.origin().ascii_serialization(),
  ];
  let arr = v8::Array::new(scope, parts.len() as i32);
  for (i, p) in parts.iter().enumerate() {
    let s = v8::String::new(scope, p).unwrap();
    arr.set_index(scope, i as u32, s.into());
  }
  arr.into()
}

/// urlParse(input, base|undefined) -> [href, protocol, username, password, host, hostname, port,
/// pathname, search, hash, origin] | null
fn n_url_parse(scope: &mut v8::PinScope, a: v8::FunctionCallbackArguments, mut rv: v8::ReturnValue<v8::Value>) {
  let input = arg_str(scope, &a, 0);
  let r = if a.get(1).is_undefined() {
    url::Url::parse(&input)
  } else {
    let base = arg_str(scope, &a, 1);
    url::Url::parse(&base).and_then(|b| b.join(&input))
  };
  match r {
    Ok(u) => {
      let v = url_parts(scope, &u);
      rv.set(v)
    }
    Err(_) => rv.set_null(),
  }
}

/// urlSet(href, component, value) -> parts | null
fn n_url_set(scope: &mut v8::PinScope, a: v8::FunctionCallbackArguments, mut rv: v8::ReturnValue<v8::Value>) {
  let href = arg_str(scope, &a, 0);
  let what = arg_str(scope, &a, 1);
  let val = arg_str(scope, &a, 2);
  let Ok(mut u) = url::Url::parse(&href) else { return rv.set_null() };
  let ok = match what.as_str() {
    "protocol" => u.set_scheme(val.trim_end_matches(':')).is_ok(),
    "username" => u.set_username(&val).is_ok(),
    "password" => u.set_password(if val.is_empty() { None } else { Some(&val) }).is_ok(),
    "host" => {
      let (h, p) = match val.rsplit_once(':') {
        Some((h, p)) if !h.ends_with(']') || val.ends_with(']') == false => (h.to_string(), Some(p.to_string())),
        _ => (val.clone(), None),
      };
      let ok = u.set_host(Some(&h)).is_ok();
      if ok {
        if let Some(p) = p {
          let _ = u.set_port(p.parse::<u16>().ok());
        }
      }
      ok
    }
    "hostname" => u.set_host(Some(&val)).is_ok(),
    "port" => {
      if val.is_empty() {
        u.set_port(None).is_ok()
      } else {
        match val.chars().take_while(|c| c.is_ascii_digit()).collect::<String>().parse::<u16>() {
          Ok(p) => u.set_port(Some(p)).is_ok(),
          Err(_) => true,
        }
      }
    }
    "pathname" => {
      u.set_path(&val);
      true
    }
    "search" => {
      let q = val.strip_prefix('?').unwrap_or(&val);
      u.set_query(if q.is_empty() { None } else { Some(q) });
      true
    }
    "hash" => {
      let f = val.strip_prefix('#').unwrap_or(&val);
      u.set_fragment(if f.is_empty() { None } else { Some(f) });
      true
    }
    _ => false,
  };
  let _ = ok;
  let v = url_parts(scope, &u);
  rv.set(v)
}

/// zNew(format: "gzip"|"deflate"|"deflate-raw", decompress) -> id
fn n_z_new(scope: &mut v8::PinScope, a: v8::FunctionCallbackArguments, mut rv: v8::ReturnValue<v8::Value>) {
  let fmt = arg_str(scope, &a, 0);
  let de = a.get(1).boolean_value(scope);
  let lvl = flate2::Compression::default();
  let z = match (fmt.as_str(), de) {
    ("deflate", false) => ZStream::Comp(flate2::Compress::new(lvl, true), false),
    ("deflate-raw", false) => ZStream::Comp(flate2::Compress::new(lvl, false), false),
    ("gzip", false) => ZStream::Gz(GzEnc { inner: flate2::Compress::new(lvl, false), crc: flate2::Crc::new(), header: false }),
    ("deflate", true) => ZStream::Decomp(flate2::Decompress::new(true)),
    ("deflate-raw", true) => ZStream::Decomp(flate2::Decompress::new(false)),
    ("gzip", true) => ZStream::Gunzip(GunzipState { inner: flate2::Decompress::new(false), header: vec![], header_done: false, trailer: 0 }),
    _ => return throw_type(scope, "Unsupported compression format"),
  };
  let id = st(|s| {
    if s.zs.len() >= MAX_ZSTREAMS {
      return None;
    }
    s.next_z += 1;
    s.zs.insert(s.next_z, z);
    Some(s.next_z)
  });
  match id {
    Some(id) => rv.set_uint32(id),
    None => throw_range(scope, "too many open compression streams"),
  }
}

fn z_run_c(c: &mut flate2::Compress, mut input: &[u8], flush: flate2::FlushCompress, out: &mut Vec<u8>) -> Result<(), ()> {
  loop {
    out.reserve(32 * 1024);
    let before_in = c.total_in();
    let st = c.compress_vec(input, out, flush).map_err(|_| ())?;
    input = &input[(c.total_in() - before_in) as usize..];
    if st == flate2::Status::StreamEnd {
      return Ok(());
    }
    if input.is_empty() && out.len() < out.capacity() {
      return Ok(());
    }
  }
}

fn z_run_d(d: &mut flate2::Decompress, mut input: &[u8], out: &mut Vec<u8>, limit: usize) -> Result<usize, ()> {
  loop {
    out.reserve(64 * 1024);
    let before_in = d.total_in();
    let st = d.decompress_vec(input, out, flate2::FlushDecompress::None).map_err(|_| ())?;
    let used = (d.total_in() - before_in) as usize;
    input = &input[used..];
    if out.len() > limit {
      return Err(());
    }
    if st == flate2::Status::StreamEnd {
      return Ok(input.len());
    }
    if input.is_empty() && out.len() < out.capacity() {
      return Ok(0);
    }
  }
}

/// zWrite(id, bytes, finish) -> Uint8Array
fn n_z_write(scope: &mut v8::PinScope, a: v8::FunctionCallbackArguments, mut rv: v8::ReturnValue<v8::Value>) {
  let id = arg_u32(scope, &a, 0);
  let input = bytes_of(scope, a.get(1)).unwrap_or_default();
  let finish = a.get(2).boolean_value(scope);
  // Upper bound for one decompressed chunk: the heap limit protects V8, this protects the Rust side.
  let limit = 256usize << 20;
  let r: Result<Vec<u8>, ()> = st(|s| {
    let Some(z) = s.zs.get_mut(&id) else { return Err(()) };
    let mut out = Vec::new();
    let flush = if finish { flate2::FlushCompress::Finish } else { flate2::FlushCompress::None };
    match z {
      ZStream::Comp(c, _) => z_run_c(c, &input, flush, &mut out)?,
      ZStream::Gz(g) => {
        if !g.header {
          out.extend_from_slice(&[0x1f, 0x8b, 8, 0, 0, 0, 0, 0, 0, 0xff]);
          g.header = true;
        }
        g.crc.update(&input);
        z_run_c(&mut g.inner, &input, flush, &mut out)?;
        if finish {
          out.extend_from_slice(&g.crc.sum().to_le_bytes());
          out.extend_from_slice(&g.crc.amount().to_le_bytes());
        }
      }
      ZStream::Decomp(d) => {
        z_run_d(d, &input, &mut out, limit)?;
      }
      ZStream::Gunzip(g) => {
        let mut data: &[u8] = &input;
        if !g.header_done {
          g.header.extend_from_slice(data);
          let h = &g.header;
          if h.len() < 10 {
            data = &[];
          } else {
            if h[0] != 0x1f || h[1] != 0x8b || h[2] != 8 {
              return Err(());
            }
            let flg = h[3];
            let mut i = 10;
            let need = |i: usize| i <= h.len();
            if flg & 4 != 0 {
              if h.len() < i + 2 { return Ok(vec![]) }
              i += 2 + u16::from_le_bytes([h[i], h[i + 1]]) as usize;
            }
            for bit in [8u8, 16u8] {
              if flg & bit != 0 {
                match h[i.min(h.len())..].iter().position(|&c| c == 0) {
                  Some(p) => i += p + 1,
                  None => return Ok(vec![]),
                }
              }
            }
            if flg & 2 != 0 {
              i += 2;
            }
            if !need(i) {
              return Ok(vec![]);
            }
            let rest = g.header[i..].to_vec();
            g.header_done = true;
            g.header.clear();
            g.header.extend_from_slice(&rest);
            let rest = std::mem::take(&mut g.header);
            let left = z_run_d(&mut g.inner, &rest, &mut out, limit)?;
            g.trailer += left;
            data = &[];
          }
        }
        if g.header_done && !data.is_empty() {
          let left = z_run_d(&mut g.inner, data, &mut out, limit)?;
          g.trailer += left;
        }
      }
    }
    if finish {
      s.zs.remove(&id);
    }
    Ok(out)
  });
  match r {
    Ok(b) => {
      let u = new_u8(scope, &b);
      rv.set(u.into())
    }
    Err(()) => {
      st(|s| s.zs.remove(&id));
      throw_type(scope, "compression stream error (corrupt data or limit exceeded)")
    }
  }
}

fn n_z_close(scope: &mut v8::PinScope, a: v8::FunctionCallbackArguments, _rv: v8::ReturnValue<v8::Value>) {
  let id = arg_u32(scope, &a, 0);
  st(|s| s.zs.remove(&id));
}

macro_rules! natives {
  ($($name:literal => $f:ident),* $(,)?) => {
    fn native_list() -> Vec<(&'static str, v8::FunctionCallback)> {
      use v8::MapFnTo;
      vec![$(($name, $f.map_fn_to())),*]
    }
  };
}

natives! {
  "write" => n_write,
  "writeErr" => n_write_err,
  "exit" => n_exit,
  "setExitCode" => n_set_exit_code,
  "getExitCode" => n_get_exit_code,
  "timerStart" => n_timer_start,
  "timerCancel" => n_timer_cancel,
  "timerRef" => n_timer_ref,
  "readStart" => n_read_start,
  "readRef" => n_read_ref,
  "setCallbacks" => n_set_callbacks,
  "heapStats" => n_heap_stats,
  "randomFill" => n_random_fill,
  "now" => n_now,
  "timeOrigin" => n_time_origin,
  "utf8Encode" => n_utf8_encode,
  "utf8EncodeInto" => n_utf8_encode_into,
  "utf8Decode" => n_utf8_decode,
  "digest" => n_digest,
  "hmac" => n_hmac,
  "urlParse" => n_url_parse,
  "urlSet" => n_url_set,
  "zNew" => n_z_new,
  "zWrite" => n_z_write,
  "zClose" => n_z_close,
}

fn external_refs() -> std::borrow::Cow<'static, [v8::ExternalReference]> {
  let v: Vec<v8::ExternalReference> = native_list().into_iter().map(|(_, f)| v8::ExternalReference { function: f }).collect();
  std::borrow::Cow::Owned(v)
}

// ------------------------------------------------------------------------------------- V8 setup

struct Opts {
  heap_mib: usize,
  idle_ms: Option<u64>,
  jitless: bool,
  make_snapshot: Option<String>,
  info: bool,
  extra_flags: String,
  t262: Option<String>,
  t262_module: Option<String>,
  rest: Vec<String>,
}

fn parse_args() -> Opts {
  let mut o = Opts { heap_mib: 0, idle_ms: None, jitless: false, make_snapshot: None, info: false, extra_flags: String::new(), t262: None, t262_module: None, rest: vec![] };
  let mut it = std::env::args().skip(1);
  while let Some(a) = it.next() {
    match a.as_str() {
      "--heap-mib" => o.heap_mib = it.next().and_then(|v| v.parse().ok()).unwrap_or(0),
      "--idle-ms" => o.idle_ms = it.next().and_then(|v| v.parse().ok()),
      "--jitless" => o.jitless = true,
      "--make-snapshot" => o.make_snapshot = it.next(),
      "--info" => o.info = true,
      "--t262" => o.t262 = it.next(),
      "--t262-module" => o.t262_module = it.next(),
      // development only (measurements); runtime.json never passes it
      "--x-v8-flags" => o.extra_flags = it.next().unwrap_or_default(),
      "--" => {
        o.rest.extend(it);
        break;
      }
      _ => {
        o.rest.push(a);
        o.rest.extend(it);
        break;
      }
    }
  }
  o
}

fn v8_flags(jitless: bool) -> String {
  // --single-threaded: no V8 worker threads (GC, compiler); one OS thread per script.
  // --stack-size=1800 (KiB): JS runs on the main thread (8 MiB stack, tsbox sets no RLIMIT_STACK); 900 was too
  //   little for 10k-deep recursion in the jitless interpreter (bigger frames). Overflow -> RangeError.
  // --enable-sharedarraybuffer-per-context without an embedder callback: no SharedArrayBuffer constructor.
  // WebAssembly: the global is deleted in boot.js and code generation is refused by a callback.
  // --rehash-snapshot: the string hash seed comes from V8's built-in snapshot and is the same in every build of
  //   this V8 (public); rehashing at start gives every isolate its own random seed (no hash flooding).
  let mut f = String::from("--single-threaded --enable-sharedarraybuffer-per-context --stack-size=1800 --rehash-snapshot");
  if jitless {
    f.push_str(" --jitless");
  }
  f
}

fn init_v8(jitless: bool, extra: &str) {
  v8::V8::set_flags_from_string(&format!("{} {extra}", v8_flags(jitless)));
  let _ = v8::icu::set_common_data_78(deno_core_icudata::ICU_DATA);
  let platform = v8::new_single_threaded_default_platform(false).make_shared();
  v8::V8::initialize_platform(platform);
  v8::V8::initialize();
}

extern "C" fn near_heap_limit(_data: *mut std::ffi::c_void, current: usize, _initial: usize) -> usize {
  eprint(&format!("\nReached heap limit ({} MiB)\n", current >> 20));
  hard_exit(EXIT_HEAP)
}

extern "C" fn oom_handler(location: *const std::ffi::c_char, _details: &v8::OomDetails) {
  let loc = if location.is_null() { String::new() } else { unsafe { std::ffi::CStr::from_ptr(location) }.to_string_lossy().into_owned() };
  eprint(&format!("\nReached heap limit (V8 out of memory: {loc})\n"));
  hard_exit(EXIT_HEAP)
}

extern "C" fn deny_wasm(_context: v8::Local<v8::Context>, _source: v8::Local<v8::String>) -> bool {
  false
}

extern "C" fn promise_reject(msg: v8::PromiseRejectMessage) {
  v8::callback_scope!(unsafe scope, &msg);
  let p = msg.get_promise();
  match msg.get_event() {
    v8::PromiseRejectEvent::PromiseRejectWithNoHandler => {
      let v = msg.get_value().unwrap_or_else(|| v8::undefined(scope).into());
      let gp = v8::Global::new(scope, p);
      let gv = v8::Global::new(scope, v);
      st(|s| s.rejections.push((gp, gv)));
    }
    v8::PromiseRejectEvent::PromiseHandlerAddedAfterReject => {
      let gp = v8::Global::new(scope, p);
      st(|s| s.rejections.retain(|(q, _)| *q != gp));
    }
    _ => {}
  }
}

extern "C" fn import_meta(context: v8::Local<v8::Context>, _module: v8::Local<v8::Module>, meta: v8::Local<v8::Object>) {
  v8::callback_scope!(unsafe scope, context);
  let url = ARTIFACT_URL.with(|u| u.borrow().clone());
  let k = v8::String::new(scope, "url").unwrap();
  let v = v8::String::new(scope, &url).unwrap();
  meta.set(scope, k.into(), v.into());
  let k = v8::String::new(scope, "main").unwrap();
  let t = v8::Boolean::new(scope, true);
  meta.set(scope, k.into(), t.into());
}

thread_local! {
  static ARTIFACT_URL: RefCell<String> = RefCell::new(String::new());
}

fn dynamic_import<'s>(
  scope: &mut v8::PinScope<'s, '_>,
  _host_defined_options: v8::Local<'s, v8::Data>,
  _resource_name: v8::Local<'s, v8::Value>,
  specifier: v8::Local<'s, v8::String>,
  _import_attributes: v8::Local<'s, v8::FixedArray>,
) -> Option<v8::Local<'s, v8::Promise>> {
  let spec = specifier.to_rust_string_lossy(scope);
  let resolver = v8::PromiseResolver::new(scope)?;
  let m = v8::String::new(scope, &format!("TypeError: dynamic import is not available in tsbox (\"{}\")", spec.chars().take(100).collect::<String>())).unwrap();
  let e = v8::Exception::type_error(scope, m);
  resolver.reject(scope, e);
  Some(resolver.get_promise(scope))
}

fn resolve_module<'s>(
  context: v8::Local<'s, v8::Context>,
  specifier: v8::Local<'s, v8::String>,
  _import_attributes: v8::Local<'s, v8::FixedArray>,
  _referrer: v8::Local<'s, v8::Module>,
) -> Option<v8::Local<'s, v8::Module>> {
  v8::callback_scope!(unsafe scope, context);
  let spec = specifier.to_rust_string_lossy(scope);
  let m = v8::String::new(scope, &format!("import of \"{spec}\" is not available in tsbox (the artifact must be a single bundled module)")).unwrap();
  let e = v8::Exception::type_error(scope, m);
  scope.throw_exception(e);
  None
}

fn setup_isolate(isolate: &mut v8::Isolate) {
  isolate.set_microtasks_policy(v8::MicrotasksPolicy::Explicit);
  isolate.set_promise_reject_callback(promise_reject);
  isolate.set_host_import_module_dynamically_callback(dynamic_import);
  isolate.set_host_initialize_import_meta_object_callback(import_meta);
  isolate.set_allow_wasm_code_generation_callback(deny_wasm);
  isolate.set_oom_error_handler(oom_handler);
  isolate.set_capture_stack_trace_for_uncaught_exceptions(true, 10);
}

/// Evaluates boot.js in the current context; returns its init function.
fn run_boot<'s>(scope: &mut v8::PinScope<'s, '_>) -> v8::Local<'s, v8::Function> {
  let native = v8::Object::new(scope);
  for (name, cb) in native_list() {
    let f = v8::Function::builder_raw(cb).build(scope).unwrap();
    let k = v8::String::new(scope, name).unwrap();
    native.set(scope, k.into(), f.into());
  }
  let src = v8::String::new(scope, BOOT_JS).unwrap();
  let name = v8::String::new(scope, "tsbox:boot.js").unwrap();
  let origin = v8::ScriptOrigin::new(scope, name.into(), 0, 0, false, 0, None, false, false, false, None);
  let f = {
    v8::tc_scope!(let tc, scope);
    let script = v8::Script::compile(tc, src, Some(&origin));
    let f = script.and_then(|s| s.run(tc)).and_then(|v| v8::Local::<v8::Function>::try_from(v).ok());
    let Some(f) = f else {
      let msg = tc.exception().map(|e| e.to_rust_string_lossy(tc)).unwrap_or_default();
      let st = tc.stack_trace().map(|e| e.to_rust_string_lossy(tc)).unwrap_or_default();
      eprint(&format!("tsbox-js: boot.js failed: {msg}\n{st}\n"));
      hard_exit(70)
    };
    v8::Global::new(tc, f)
  };
  let f = v8::Local::new(scope, &f);
  let undef = v8::undefined(scope);
  let init = f.call(scope, undef.into(), &[native.into()]);
  match init.and_then(|v| v8::Local::<v8::Function>::try_from(v).ok()) {
    Some(i) => i,
    None => {
      eprint("tsbox-js: boot.js did not return the init function\n");
      hard_exit(70)
    }
  }
}

fn make_snapshot(out: &str) {
  let mut iso = v8::Isolate::snapshot_creator(Some(external_refs()), None);
  {
    v8::scope!(let scope, &mut iso);
    let context = v8::Context::new(scope, Default::default());
    let scope = &mut v8::ContextScope::new(scope, context);
    let init = run_boot(scope);
    scope.add_context_data(context, init);
    scope.set_default_context(context);
  }
  let blob = iso.create_blob(v8::FunctionCodeHandling::Keep).expect("create_blob");
  std::fs::write(out, &*blob).expect("write snapshot");
  eprintln!("snapshot: {} bytes -> {out}", blob.len());
}

// ------------------------------------------------------------------------------------- the loop

fn report_exception(scope: &mut v8::PinScope, kind: &str, exc: v8::Local<v8::Value>) {
  let cb = st(|s| s.cb_error.clone());
  if let Some(cb) = cb {
    let f = v8::Local::new(scope, &cb);
    let k = v8::String::new(scope, kind).unwrap();
    let undef = v8::undefined(scope);
    let done = {
      v8::tc_scope!(let tc, scope);
      f.call(tc, undef.into(), &[k.into(), exc]).is_some() || tc.has_terminated()
    };
    if done {
      return;
    }
  }
  let s = exc.to_rust_string_lossy(scope);
  eprint(&format!("error: Uncaught {}{s}\n", if kind == "rejection" { "(in promise) " } else { "" }));
  hard_exit(1)
}

/// Calls f(args); an exception goes to the uncaught handler.
fn call_js(scope: &mut v8::PinScope, f: &v8::Global<v8::Function>, args: &[v8::Local<v8::Value>]) {
  // Own handle scope: the handles of a call die with it (the caller's loop runs for the process lifetime).
  v8::scope!(let scope, scope);
  let f = v8::Local::new(scope, f);
  let undef = v8::undefined(scope);
  let exc = {
    v8::tc_scope!(let tc, scope);
    if f.call(tc, undef.into(), args).is_none() && !tc.has_terminated() {
      tc.exception().map(|e| v8::Global::new(tc, e))
    } else {
      None
    }
  };
  if let Some(e) = exc {
    let e = v8::Local::new(scope, &e);
    report_exception(scope, "error", e);
  }
}

fn microtasks(scope: &mut v8::PinScope) {
  scope.perform_microtask_checkpoint();
  loop {
    let rej = st(|s| std::mem::take(&mut s.rejections));
    if rej.is_empty() {
      break;
    }
    let main = st(|s| s.main_promise.clone());
    for (p, v) in rej {
      if main.as_ref() == Some(&p) {
        continue; // reported by the main loop as an error of the module
      }
      let v = v8::Local::new(scope, &v);
      report_exception(scope, "rejection", v);
    }
    scope.perform_microtask_checkpoint();
  }
}

fn event_loop(outer: &mut v8::PinScope) -> i32 {
  let mut buf = vec![0u8; 64 * 1024];
  let mut main_done = false;
  loop {
    // A handle scope per turn: Locals created here (stdin chunks, timer ids, the main promise) would otherwise
    // live in the outer scope until the process ends, together with what they reference (an ArrayBuffer per
    // stdin chunk): steady growth outside the JS heap.
    v8::scope!(let scope, outer);
    microtasks(scope);
    if !main_done {
      if let Some(p) = st(|s| s.main_promise.clone()) {
        let p = v8::Local::new(scope, &p);
        match p.state() {
          v8::PromiseState::Pending => {}
          v8::PromiseState::Fulfilled => main_done = true,
          v8::PromiseState::Rejected => {
            main_done = true;
            let e = p.result(scope);
            report_exception(scope, "error", e);
            microtasks(scope);
          }
        }
      } else {
        main_done = true;
      }
    }
    // Is anything keeping the process alive?
    let (alive, reading, next) = st(|s| {
      let refed_timer = s.timers.values().any(|t| t.refed);
      let next = s.timers.values().map(|t| t.deadline).min();
      (refed_timer || (s.reading && s.read_ref), s.reading, next)
    });
    if !alive {
      break;
    }
    let timeout_ms: i32 = match next {
      None => -1,
      Some(d) => {
        let now = Instant::now();
        if d <= now { 0 } else { ((d - now).as_micros().div_ceil(1000)).min(i32::MAX as u128) as i32 }
      }
    };
    if reading {
      let mut p = libc::pollfd { fd: 0, events: libc::POLLIN, revents: 0 };
      let r = unsafe { libc::poll(&mut p, 1, timeout_ms) };
      if r > 0 && p.revents & (libc::POLLIN | libc::POLLHUP | libc::POLLERR) != 0 {
        let n = loop {
          let n = unsafe { libc::read(0, buf.as_mut_ptr() as *mut _, buf.len()) };
          if n < 0 && std::io::Error::last_os_error().raw_os_error() == Some(libc::EINTR) {
            continue;
          }
          break n;
        };
        let cb = st(|s| s.cb_stdin.clone());
        if n <= 0 {
          st(|s| s.reading = false);
          if let Some(cb) = cb {
            let null = v8::null(scope);
            call_js(scope, &cb, &[null.into()]);
          }
        } else if let Some(cb) = cb {
          let u = new_u8(scope, &buf[..n as usize]);
          call_js(scope, &cb, &[u.into()]);
        }
        microtasks(scope);
      }
    } else if timeout_ms > 0 {
      std::thread::sleep(Duration::from_millis(timeout_ms as u64));
    } else if timeout_ms < 0 {
      // unreachable: alive without timers and without stdin
      break;
    }
    // Expired timers, in deadline order.
    let now = Instant::now();
    let mut due: Vec<(Instant, u64, u32)> = st(|s| {
      s.timers.iter().filter(|(_, t)| t.deadline <= now).map(|(id, t)| (t.deadline, t.seq, *id)).collect()
    });
    due.sort();
    let cb = st(|s| s.cb_timer.clone());
    for (_, seq, id) in due {
      // The timer may have been cancelled or replaced by an earlier callback.
      let fire = st(|s| match s.timers.get_mut(&id) {
        Some(t) if t.seq == seq => {
          match t.interval {
            Some(iv) => t.deadline = Instant::now() + iv,
            None => {
              s.timers.remove(&id);
            }
          }
          true
        }
        _ => false,
      });
      if fire {
        if let Some(cb) = &cb {
          let n = v8::Integer::new_from_unsigned(scope, id);
          call_js(scope, cb, &[n.into()]);
        }
        microtasks(scope);
      }
    }
  }
  if !main_done {
    eprint("error: Top-level await promise never resolved\n");
    return 1;
  }
  if let Some(cb) = st(|s| s.cb_unload.clone()) {
    call_js(outer, &cb, &[]);
    microtasks(outer);
  }
  st(|s| s.exit_code)
}

fn run_script(scope: &mut v8::PinScope, init: v8::Local<v8::Function>, path: &str, args: &[String]) -> i32 {
  // Per-process initialisation of the glue layer: script arguments, host object.
  let arr = v8::Array::new(scope, args.len() as i32);
  for (i, a) in args.iter().enumerate() {
    let s = v8::String::new(scope, a).unwrap();
    arr.set_index(scope, i as u32, s.into());
  }
  let ver = v8::String::new(scope, &format!("tsbox-js {} (v8 {})", env!("CARGO_PKG_VERSION"), v8::V8::get_version())).unwrap();
  let undef = v8::undefined(scope);
  {
    v8::tc_scope!(let tc, scope);
    if init.call(tc, undef.into(), &[arr.into(), ver.into()]).is_none() {
      let msg = tc.exception().map(|e| e.to_rust_string_lossy(tc)).unwrap_or_default();
      eprint(&format!("tsbox-js: init failed: {msg}\n"));
      return 70;
    }
  }
  // The artifact (read before any script code runs; no file access afterwards).
  let mut src = String::new();
  if let Err(e) = std::fs::File::open(path).and_then(|mut f| f.read_to_string(&mut src)) {
    eprint(&format!("tsbox-js: cannot read {path}: {e}\n"));
    return 70;
  }
  let abs = std::fs::canonicalize(path).map(|p| p.to_string_lossy().into_owned()).unwrap_or_else(|_| path.to_string());
  let url = format!("file://{abs}");
  ARTIFACT_URL.with(|u| *u.borrow_mut() = url.clone());
  let code = v8::String::new(scope, &src).unwrap();
  drop(src);
  let name = v8::String::new(scope, &url).unwrap();
  let origin = v8::ScriptOrigin::new(scope, name.into(), 0, 0, false, 1, None, false, false, true, None);
  let mut source = v8::script_compiler::Source::new(code, Some(&origin));
  let promise = {
    v8::tc_scope!(let tc, scope);
    let module = v8::script_compiler::compile_module(tc, &mut source);
    let ok = module.and_then(|m| m.instantiate_module(tc, resolve_module).map(|_| m));
    let res = ok.and_then(|m| m.evaluate(tc));
    match res {
      Some(v) => v8::Local::<v8::Promise>::try_from(v).ok().map(|p| v8::Global::new(tc, p)),
      None => {
        // Syntax or link error: there is no script code running yet, so print and fail.
        let msg = tc.message().map(|m| {
          let t = m.get(tc).to_rust_string_lossy(tc);
          let line = m.get_line_number(tc).unwrap_or(0);
          format!("{t}\n    at {url}:{line}")
        });
        let st = tc.stack_trace().map(|s| s.to_rust_string_lossy(tc));
        eprint(&format!("error: {}\n", st.or(msg).unwrap_or_else(|| "module failed".into())));
        return 1;
      }
    }
  };
  st(|s| s.main_promise = promise);
  event_loop(scope)
}

fn main() {
  let mut o = parse_args();
  // A jitless build (TSBOX_JITLESS=1 at build time) is jitless regardless of argv; its snapshot needs it.
  if option_env!("TSBOX_JITLESS").is_some() {
    o.jitless = true;
  }
  START.with(|_| {});
  let mut seed = [0u8; 8];
  let _ = getrandom::fill(&mut seed);
  st(|s| s.clock_secret = u64::from_le_bytes(seed));

  // The startup snapshot is made with fixed seeds, so the same sources give the same binary; at run time
  // --rehash-snapshot and V8's random generator (seeded per process) replace them.
  let extra = if o.make_snapshot.is_some() { format!("--hash-seed=1 --random-seed=1 {}", o.extra_flags) } else { o.extra_flags.clone() };
  init_v8(o.jitless, &extra);
  if o.info {
    println!(
      "tsbox-js {} v8 {} sandbox={} jitless={} snapshot={} bytes flags='{}'",
      env!("CARGO_PKG_VERSION"),
      v8::V8::get_version(),
      cfg!(feature = "sandbox"),
      o.jitless,
      SNAPSHOT.len(),
      v8_flags(o.jitless)
    );
    return;
  }
  if let Some(out) = &o.make_snapshot {
    make_snapshot(out);
    return;
  }

  let mut params = v8::CreateParams::default().external_references(external_refs());
  if !SNAPSHOT.is_empty() {
    params = params.snapshot_blob(v8::StartupData::from(SNAPSHOT));
  }
  if o.heap_mib > 0 {
    params = params.heap_limits(0, o.heap_mib << 20);
  }
  let mut isolate = v8::Isolate::new(params);
  setup_isolate(&mut isolate);
  if o.heap_mib > 0 {
    isolate.add_near_heap_limit_callback(near_heap_limit, std::ptr::null_mut());
  }
  let code = {
    v8::scope!(let scope, &mut isolate);
    let context = v8::Context::new(scope, Default::default());
    let scope = &mut v8::ContextScope::new(scope, context);
    let init = if SNAPSHOT.is_empty() {
      run_boot(scope)
    } else {
      match scope.get_context_data_from_snapshot_once::<v8::Function>(0) {
        Ok(f) => f,
        Err(_) => {
          eprint("tsbox-js: snapshot without init function\n");
          hard_exit(70)
        }
      }
    };
    if let Some(_t) = &o.t262 {
      #[cfg(feature = "t262")]
      {
        scope.set_host_import_module_dynamically_callback(t262::t262_dynamic_import);
        t262::run(scope, init, _t, o.t262_module.as_deref())
      }
      #[cfg(not(feature = "t262"))]
      {
        eprint("tsbox-js: built without test262 support\n");
        2
      }
    } else if let Some(ms) = o.idle_ms {
      // calibrate: an empty runtime that lives ~ms (RSS baseline of tsbox-init)
      let _ = init;
      std::thread::sleep(Duration::from_millis(ms));
      0
    } else if o.rest.is_empty() {
      eprint("usage: tsbox-js [--heap-mib N] [--jitless] <artifact.js> <sid> [params]\n");
      2
    } else {
      let path = o.rest[0].clone();
      let args: Vec<String> = o.rest[1..].to_vec();
      run_script(scope, init, &path, &args)
    }
  };
  hard_exit(code)
}

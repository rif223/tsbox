/*
 * tsbox-js: minimal JavaScript runtime for tsbox scripts on QuickJS-ng (runtime "quickjs": built for
 * wasm32-wasip1 and run by the wasmtime launcher in ../launcher; the same file also builds natively).
 *
 *   tsbox-js [--heap-mib N] [--stack-kib N] [--timer-res-us N] [--max-block-ms N] <artifact.js> <sid> [<params>]
 *   tsbox-js --idle-ms N          (calibration: empty runtime that lives N ms)
 *
 * Built in (and nothing else): fd 0 reader (poll, ref/unref), synchronous writes to fd 1/2, timers, exit,
 * heap statistics, random bytes, UTF-8 codec, SHA-1/2. No file, network, process, env or module access:
 * every import is refused, the artifact is read by this launcher before any script code runs.
 *
 * Heap limit: the allocator counts every byte the engine allocates; going over --heap-mib prints
 * "Reached heap limit" on stderr and ends the process with code 1 (like V8, an OOM is not catchable).
 */
#ifndef _GNU_SOURCE
#define _GNU_SOURCE
#endif
#include <errno.h>
#include <fcntl.h>
#include <poll.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <time.h>
#include <unistd.h>
#ifdef __wasi__
#include <wasi/api.h>
#include <malloc.h>
#else
#include <malloc.h>
#include <sys/random.h>
#include <sys/resource.h>
#endif
#include "quickjs.h"
#include "sha.h"

#ifndef TSBOX_JS_VERSION
#define TSBOX_JS_VERSION "dev"
#endif

/* runtime.js compiled to bytecode by qjsc (runtime_js.c) */
extern const uint32_t qjsc_runtime_size;
extern const uint8_t qjsc_runtime[];

/* ------------------------------------------------------------------ state */
static JSRuntime *rt;
static JSContext *ctx;
static size_t heap_limit = (size_t)512 << 20;
static size_t heap_used;
static int exit_code;
static double timer_res_ms = 0.1;
static int64_t max_block_ms; /* 0: off (tsbox's heartbeat watchdog does this) */
static int64_t block_deadline;

static double next_timer = -1; /* ms (monotonic); -1: none */
static int ref_timers;
static int reading, read_ref;
static JSValue on_data = JS_UNDEFINED, on_error = JS_UNDEFINED;
static JSValue rt_api = JS_UNDEFINED; /* object returned by runtime.js: fireTimer, uncaught, unload */
static JSValue module_promise = JS_UNDEFINED;

typedef struct Rejection {
  JSValue promise, reason;
  struct Rejection *next;
} Rejection;
static Rejection *rejections;

/* ------------------------------------------------------------------ io helpers */
static void write_all(int fd, const uint8_t *p, size_t n) {
  while (n > 0) {
    ssize_t w = write(fd, p, n);
    if (w < 0) {
      if (errno == EINTR) continue;
      if (errno == EAGAIN) {
        struct pollfd pf = {.fd = fd, .events = POLLOUT};
        poll(&pf, 1, -1);
        continue;
      }
      _exit(74); /* the protocol channel is gone */
    }
    p += w;
    n -= (size_t)w;
  }
}

static void err_str(const char *s) { write_all(2, (const uint8_t *)s, strlen(s)); }

static _Noreturn void heap_exceeded(void) {
  static const char m[] = "Reached heap limit: JavaScript heap out of memory (tsbox-js)\n";
  write_all(2, (const uint8_t *)m, sizeof m - 1);
  _exit(1);
}

static int64_t now_ns(void) {
  struct timespec ts;
  clock_gettime(CLOCK_MONOTONIC, &ts);
  return (int64_t)ts.tv_sec * 1000000000 + ts.tv_nsec;
}
static double now_ms(void) { return (double)now_ns() / 1e6; }

static void fill_random(uint8_t *p, size_t n) {
#ifdef __wasi__
  if (__wasi_random_get(p, n) != 0) _exit(71);
#else
  while (n > 0) {
    ssize_t r = getrandom(p, n > 256 ? 256 : n, 0);
    if (r < 0) {
      if (errno == EINTR) continue;
      _exit(71);
    }
    p += r;
    n -= (size_t)r;
  }
#endif
}

/* Seed of Math.random and of the Map hash (called by the patched quickjs.c in JS_NewContextRaw). */
uint64_t tsbox_seed64(void) {
  uint64_t s = 0;
  fill_random((uint8_t *)&s, sizeof s);
  return s ? s : 1;
}

/* ------------------------------------------------------------------ allocator (heap limit) */
static size_t usable(const void *p) { return p ? malloc_usable_size((void *)p) : 0; }

static void *a_malloc(void *o, size_t size) {
  (void)o;
  if (size > heap_limit || heap_used + size > heap_limit) heap_exceeded();
  void *p = malloc(size);
  if (!p) heap_exceeded();
  heap_used += usable(p);
  return p;
}
static void *a_calloc(void *o, size_t count, size_t size) {
  (void)o;
  size_t t;
  if (__builtin_mul_overflow(count, size, &t)) return NULL;
  if (t > heap_limit || heap_used + t > heap_limit) heap_exceeded();
  void *p = calloc(count, size);
  if (!p) heap_exceeded();
  heap_used += usable(p);
  return p;
}
static void a_free(void *o, void *p) {
  (void)o;
  if (!p) return;
  heap_used -= usable(p);
  free(p);
}
static void *a_realloc(void *o, void *p, size_t size) {
  (void)o;
  if (!p) return size ? a_malloc(o, size) : NULL;
  if (size == 0) {
    a_free(o, p);
    return NULL;
  }
  size_t old = usable(p);
  if (size > old && (size > heap_limit || heap_used - old + size > heap_limit)) heap_exceeded();
  void *q = realloc(p, size);
  if (!q) heap_exceeded();
  heap_used = heap_used - old + usable(q);
  return q;
}
static const JSMallocFunctions alloc_fns = {a_calloc, a_malloc, a_free, a_realloc, usable};

/* ------------------------------------------------------------------ interrupt (optional CPU slice) */
static int interrupt_handler(JSContext *r, void *o) {
  (void)r;
  (void)o;
  if (block_deadline && now_ns() > block_deadline) {
    err_str("tsbox-js: event loop blocked longer than --max-block-ms\n");
    return 1;
  }
  return 0;
}
static void enter_js(void) {
  if (max_block_ms) block_deadline = now_ns() + max_block_ms * 1000000;
}

/* ------------------------------------------------------------------ UTF-8 */
/* Length of the longest prefix of a valid UTF-8 sequence starting at p (1 if p[0] is invalid). */
static size_t utf8_seq(const uint8_t *p, size_t n, uint32_t *cp) {
  uint8_t c = p[0];
  if (c < 0x80) {
    *cp = c;
    return 1;
  }
  size_t need;
  uint32_t v;
  uint8_t lo = 0x80, hi = 0xBF;
  if (c >= 0xC2 && c <= 0xDF) need = 1, v = c & 0x1F;
  else if (c >= 0xE0 && c <= 0xEF) {
    need = 2, v = c & 0x0F;
    if (c == 0xE0) lo = 0xA0;
    if (c == 0xED) hi = 0x9F;
  } else if (c >= 0xF0 && c <= 0xF4) {
    need = 3, v = c & 0x07;
    if (c == 0xF0) lo = 0x90;
    if (c == 0xF4) hi = 0x8F;
  } else {
    *cp = 0xFFFFFFFF;
    return 1;
  }
  size_t i;
  for (i = 1; i <= need; i++) {
    if (i >= n) { /* truncated */
      *cp = 0xFFFFFFFE;
      return i;
    }
    uint8_t b = p[i];
    if (b < lo || b > hi) {
      *cp = 0xFFFFFFFF;
      return i;
    }
    lo = 0x80, hi = 0xBF;
    v = (v << 6) | (b & 0x3F);
  }
  *cp = v;
  return need + 1;
}

/* native.utf8Decode(u8, fatal) -> string (invalid sequences become U+FFFD unless fatal) */
static JSValue n_utf8_decode(JSContext *c, JSValueConst this_val, int argc, JSValueConst *argv) {
  size_t n;
  const uint8_t *p = JS_GetUint8Array(c, &n, argv[0]);
  if (!p) return JS_EXCEPTION;
  int fatal = JS_ToBool(c, argv[1]);
  size_t i = 0;
  while (i < n && p[i] < 0x80) i++;
  if (i == n) return JS_NewStringLen(c, (const char *)p, n);
  /* validate; copy with replacements only when needed */
  uint8_t *out = NULL;
  size_t o = 0, cap = 0;
  size_t start = 0;
  while (i < n) {
    if (p[i] < 0x80) {
      i++;
      continue;
    }
    uint32_t cp;
    size_t l = utf8_seq(p + i, n - i, &cp);
    if (cp < 0xFFFFFFFE) {
      i += l;
      continue;
    }
    if (fatal) {
      if (out) js_free(c, out);
      return JS_ThrowTypeError(c, "The encoded data was not valid for encoding utf-8");
    }
    if (!out) {
      cap = n + (n >> 1) + 16;
      out = js_malloc(c, cap);
      if (!out) return JS_EXCEPTION;
    }
    size_t chunk = i - start;
    if (o + chunk + 3 > cap) {
      while (o + chunk + 3 > cap) cap = cap * 2;
      uint8_t *q = js_realloc(c, out, cap);
      if (!q) {
        js_free(c, out);
        return JS_EXCEPTION;
      }
      out = q;
    }
    memcpy(out + o, p + start, chunk);
    o += chunk;
    out[o++] = 0xEF, out[o++] = 0xBF, out[o++] = 0xBD;
    i += l;
    start = i;
  }
  if (!out) return JS_NewStringLen(c, (const char *)p, n);
  size_t chunk = n - start;
  if (o + chunk > cap) {
    uint8_t *q = js_realloc(c, out, o + chunk + 1);
    if (!q) {
      js_free(c, out);
      return JS_EXCEPTION;
    }
    out = q;
  }
  memcpy(out + o, p + start, chunk);
  o += chunk;
  JSValue s = JS_NewStringLen(c, (const char *)out, o);
  js_free(c, out);
  return s;
}

/* native.utf8Incomplete(u8) -> number of trailing bytes that start a valid but unfinished sequence */
static JSValue n_utf8_incomplete(JSContext *c, JSValueConst this_val, int argc, JSValueConst *argv) {
  size_t n;
  const uint8_t *p = JS_GetUint8Array(c, &n, argv[0]);
  if (!p) return JS_EXCEPTION;
  for (size_t back = 1; back <= 3 && back <= n; back++) {
    uint8_t b = p[n - back];
    if ((b & 0xC0) == 0x80) continue; /* continuation byte: look further back */
    if (b < 0xC2) return JS_NewInt32(c, 0);
    uint32_t cp;
    size_t l = utf8_seq(p + n - back, back, &cp);
    return JS_NewInt32(c, (cp == 0xFFFFFFFE && l == back) ? (int)back : 0);
  }
  return JS_NewInt32(c, 0);
}

/* Encodes str to UTF-8; lone surrogates become U+FFFD (they come out of JS_ToCStringLen as ED A0..BF xx). */
static const char *to_utf8(JSContext *c, JSValueConst v, size_t *len) {
  const char *s = JS_ToCStringLen(c, len, v);
  if (!s) return NULL;
  uint8_t *u = (uint8_t *)s;
  for (size_t i = 0; i + 2 < *len; i++) {
    if (u[i] == 0xED && u[i + 1] >= 0xA0 && u[i + 1] <= 0xBF) {
      u[i] = 0xEF, u[i + 1] = 0xBF, u[i + 2] = 0xBD;
      i += 2;
    }
  }
  return s;
}

/* native.utf8Encode(str) -> Uint8Array */
static JSValue n_utf8_encode(JSContext *c, JSValueConst this_val, int argc, JSValueConst *argv) {
  size_t len;
  const char *s = to_utf8(c, argv[0], &len);
  if (!s) return JS_EXCEPTION;
  JSValue r = JS_NewUint8ArrayCopy(c, (const uint8_t *)s, len);
  JS_FreeCString(c, s);
  return r;
}

/* native.utf8EncodeInto(str, u8) -> [read (UTF-16 units), written] */
static JSValue n_utf8_encode_into(JSContext *c, JSValueConst this_val, int argc, JSValueConst *argv) {
  size_t cap;
  uint8_t *dst = JS_GetUint8Array(c, &cap, argv[1]);
  if (!dst) return JS_EXCEPTION;
  size_t len;
  const char *s = to_utf8(c, argv[0], &len);
  if (!s) return JS_EXCEPTION;
  const uint8_t *u = (const uint8_t *)s;
  size_t i = 0, read = 0;
  while (i < len) {
    uint8_t b = u[i];
    size_t l = b < 0x80 ? 1 : b < 0xE0 ? 2 : b < 0xF0 ? 3 : 4;
    if (i + l > cap) break;
    memcpy(dst + i, u + i, l);
    i += l;
    read += l == 4 ? 2 : 1;
  }
  JS_FreeCString(c, s);
  JSValue a = JS_NewArray(c);
  JS_SetPropertyUint32(c, a, 0, JS_NewInt64(c, (int64_t)read));
  JS_SetPropertyUint32(c, a, 1, JS_NewInt64(c, (int64_t)i));
  return a;
}

/* ------------------------------------------------------------------ native functions */
static JSValue n_write(JSContext *c, JSValueConst this_val, int argc, JSValueConst *argv) {
  size_t n;
  const uint8_t *p = JS_GetUint8Array(c, &n, argv[0]);
  if (!p) return JS_EXCEPTION;
  write_all(1, p, n);
  return JS_UNDEFINED;
}

static JSValue n_write_err(JSContext *c, JSValueConst this_val, int argc, JSValueConst *argv) {
  size_t len;
  const char *s = to_utf8(c, argv[0], &len);
  if (!s) return JS_EXCEPTION;
  write_all(2, (const uint8_t *)s, len);
  JS_FreeCString(c, s);
  return JS_UNDEFINED;
}

static JSValue n_start_read(JSContext *c, JSValueConst this_val, int argc, JSValueConst *argv) {
  if (reading || !JS_IsUndefined(on_data)) return JS_ThrowTypeError(c, "startRead: already started");
  if (!JS_IsFunction(c, argv[0]) || !JS_IsFunction(c, argv[1])) return JS_ThrowTypeError(c, "startRead: functions expected");
  on_data = JS_DupValue(c, argv[0]);
  on_error = JS_DupValue(c, argv[1]);
  reading = 1;
  read_ref = 1;
  return JS_UNDEFINED;
}

static JSValue n_read_ref(JSContext *c, JSValueConst this_val, int argc, JSValueConst *argv) {
  read_ref = JS_ToBool(c, argv[0]);
  return JS_UNDEFINED;
}

static JSValue n_exit(JSContext *c, JSValueConst this_val, int argc, JSValueConst *argv) {
  int code = 0;
  JS_ToInt32(c, &code, argv[0]);
  _exit(code & 0xFF);
}

static JSValue n_set_exit_code(JSContext *c, JSValueConst this_val, int argc, JSValueConst *argv) {
  JS_ToInt32(c, &exit_code, argv[0]);
  return JS_UNDEFINED;
}

static JSValue n_timer_state(JSContext *c, JSValueConst this_val, int argc, JSValueConst *argv) {
  if (JS_ToFloat64(c, &next_timer, argv[0]) || JS_ToInt32(c, &ref_timers, argv[1])) return JS_EXCEPTION;
  return JS_UNDEFINED;
}

static JSValue n_now(JSContext *c, JSValueConst this_val, int argc, JSValueConst *argv) {
  return JS_NewFloat64(c, now_ms());
}

static JSValue n_memory(JSContext *c, JSValueConst this_val, int argc, JSValueConst *argv) {
  JSValue a = JS_NewArray(c);
  JS_SetPropertyUint32(c, a, 0, JS_NewInt64(c, (int64_t)heap_used));
  JS_SetPropertyUint32(c, a, 1, JS_NewInt64(c, (int64_t)heap_limit));
  return a;
}

static JSValue n_random(JSContext *c, JSValueConst this_val, int argc, JSValueConst *argv) {
  size_t n;
  uint8_t *p = JS_GetUint8Array(c, &n, argv[0]);
  if (!p) return JS_EXCEPTION;
  fill_random(p, n);
  return JS_UNDEFINED;
}

/* native.digest(alg: 1|256|384|512, u8) -> ArrayBuffer */
static JSValue n_digest(JSContext *c, JSValueConst this_val, int argc, JSValueConst *argv) {
  int alg;
  if (JS_ToInt32(c, &alg, argv[0])) return JS_EXCEPTION;
  size_t n;
  const uint8_t *p = JS_GetUint8Array(c, &n, argv[1]);
  if (!p) return JS_EXCEPTION;
  uint8_t out[64];
  size_t ol;
  switch (alg) {
  case 1: sha1(p, n, out); ol = 20; break;
  case 256: sha256(p, n, out); ol = 32; break;
  case 384: sha384(p, n, out); ol = 48; break;
  case 512: sha512(p, n, out); ol = 64; break;
  default: return JS_ThrowTypeError(c, "digest: unknown algorithm");
  }
  return JS_NewArrayBufferCopy(c, out, ol);
}

/* native.promiseState(p) -> [state(0 pending,1 fulfilled,2 rejected,-1 none), result] (inspect) */
static JSValue n_promise_state(JSContext *c, JSValueConst this_val, int argc, JSValueConst *argv) {
  JSPromiseStateEnum st = JS_PromiseState(c, argv[0]);
  JSValue a = JS_NewArray(c);
  JS_SetPropertyUint32(c, a, 0, JS_NewInt32(c, (int)st));
  if (st == JS_PROMISE_FULFILLED || st == JS_PROMISE_REJECTED) JS_SetPropertyUint32(c, a, 1, JS_PromiseResult(c, argv[0]));
  return a;
}

static JSValue n_is_proxy(JSContext *c, JSValueConst this_val, int argc, JSValueConst *argv) {
  return JS_NewBool(c, JS_IsProxy(argv[0]));
}

/* native.proxyTarget(p) -> target (null when revoked); inspect shows proxies without running traps */
static JSValue n_proxy_target(JSContext *c, JSValueConst this_val, int argc, JSValueConst *argv) {
  if (!JS_IsProxy(argv[0])) return JS_UNDEFINED;
  JSValue t = JS_GetProxyTarget(c, argv[0]);
  if (JS_IsException(t)) {
    JS_FreeValue(c, JS_GetException(c));
    return JS_NULL;
  }
  return t;
}

static const JSCFunctionListEntry native_funcs[] = {
    JS_CFUNC_DEF("proxyTarget", 1, n_proxy_target),
    JS_CFUNC_DEF("write", 1, n_write),
    JS_CFUNC_DEF("writeErr", 1, n_write_err),
    JS_CFUNC_DEF("startRead", 2, n_start_read),
    JS_CFUNC_DEF("readRef", 1, n_read_ref),
    JS_CFUNC_DEF("exit", 1, n_exit),
    JS_CFUNC_DEF("setExitCode", 1, n_set_exit_code),
    JS_CFUNC_DEF("timerState", 2, n_timer_state),
    JS_CFUNC_DEF("now", 0, n_now),
    JS_CFUNC_DEF("memory", 0, n_memory),
    JS_CFUNC_DEF("random", 1, n_random),
    JS_CFUNC_DEF("digest", 2, n_digest),
    JS_CFUNC_DEF("utf8Encode", 1, n_utf8_encode),
    JS_CFUNC_DEF("utf8EncodeInto", 2, n_utf8_encode_into),
    JS_CFUNC_DEF("utf8Decode", 2, n_utf8_decode),
    JS_CFUNC_DEF("utf8Incomplete", 1, n_utf8_incomplete),
    JS_CFUNC_DEF("promiseState", 1, n_promise_state),
    JS_CFUNC_DEF("isProxy", 1, n_is_proxy),
};

/* ------------------------------------------------------------------ errors */
static void exit_after_unhandled(void) {
  /* no handler (or the handler threw): like Deno without listeners, the process ends with 1 */
  _exit(1);
}

/* Reports err through runtime.js (onUncaught of @tsbox/core); exits when nobody handles it. */
static void report(const char *kind, JSValue err) {
  JSValue fn = JS_GetPropertyStr(ctx, rt_api, "uncaught");
  JSValue args[2] = {JS_NewString(ctx, kind), err};
  enter_js();
  JSValue r = JS_Call(ctx, fn, JS_UNDEFINED, 2, args);
  JS_FreeValue(ctx, fn);
  JS_FreeValue(ctx, args[0]);
  JS_FreeValue(ctx, err);
  if (JS_IsException(r)) {
    JSValue e = JS_GetException(ctx);
    const char *s = JS_ToCString(ctx, e);
    err_str("tsbox-js: error in the uncaught-error handler: ");
    err_str(s ? s : "?");
    err_str("\n");
    exit_after_unhandled();
  }
  int handled = JS_ToBool(ctx, r);
  JS_FreeValue(ctx, r);
  if (!handled) exit_after_unhandled();
}

static void report_exception(void) {
  JSValue e = JS_GetException(ctx);
  if (JS_IsUncatchableError(e)) { /* interrupted (--max-block-ms) */
    JS_FreeValue(ctx, e);
    _exit(1);
  }
  report("error", e);
}

static void rejection_tracker(JSContext *c, JSValueConst promise, JSValueConst reason, bool is_handled, void *o) {
  (void)o;
  if (!is_handled) {
    Rejection *r = js_malloc(c, sizeof *r);
    if (!r) return;
    r->promise = JS_DupValue(c, promise);
    r->reason = JS_DupValue(c, reason);
    r->next = rejections;
    rejections = r;
    return;
  }
  for (Rejection **pp = &rejections; *pp; pp = &(*pp)->next) {
    Rejection *r = *pp;
    if (JS_VALUE_GET_PTR(r->promise) == JS_VALUE_GET_PTR(promise)) {
      *pp = r->next;
      JS_FreeValue(c, r->promise);
      JS_FreeValue(c, r->reason);
      js_free(c, r);
      return;
    }
  }
}

/* Microtask checkpoint: runs all jobs, then reports promises that are still rejected without handler. */
static void run_jobs(void) {
  for (;;) {
    for (;;) {
      JSContext *c1;
      enter_js();
      int r = JS_ExecutePendingJob(rt, &c1);
      if (r == 0) break;
      if (r < 0) report_exception();
    }
    if (!rejections) return;
    /* oldest first */
    Rejection *list = NULL;
    while (rejections) {
      Rejection *r = rejections;
      rejections = r->next;
      r->next = list;
      list = r;
    }
    while (list) {
      Rejection *r = list;
      list = r->next;
      int is_module = JS_VALUE_GET_PTR(r->promise) == JS_VALUE_GET_PTR(module_promise);
      JS_FreeValue(ctx, r->promise);
      JSValue reason = r->reason;
      js_free(ctx, r);
      report(is_module ? "error" : "rejection", reason);
    }
  }
}

/* ------------------------------------------------------------------ modules */
static JSModuleDef *module_loader(JSContext *c, const char *name, void *o) {
  (void)o;
  JS_ThrowReferenceError(c, "tsbox-js: imports are disabled (module '%s'); scripts are bundled", name);
  return NULL;
}

#ifdef __wasi__
/* quickjs-wasm: there are no preopened directories; the launcher hands the artifact over by these imports. */
__attribute__((import_module("tsbox"), import_name("artifact_size"))) extern uint32_t tsbox_artifact_size(void);
__attribute__((import_module("tsbox"), import_name("artifact_read"))) extern uint32_t tsbox_artifact_read(uint8_t *buf, uint32_t len);
__attribute__((import_module("tsbox"), import_name("progress"))) extern void tsbox_progress(void);

static char *read_file(const char *path, size_t *len) {
  (void)path;
  uint32_t n = tsbox_artifact_size();
  char *b = malloc((size_t)n + 1);
  if (!b) return NULL;
  if (tsbox_artifact_read((uint8_t *)b, n) != n) {
    free(b);
    errno = EIO;
    return NULL;
  }
  b[n] = 0;
  *len = n;
  return b;
}
#else
static void tsbox_progress(void) {}
static char *read_file(const char *path, size_t *len) {
  int fd = open(path, O_RDONLY | O_CLOEXEC);
  if (fd < 0) return NULL;
  size_t cap = 1 << 16, n = 0;
  char *b = malloc(cap + 1);
  for (;;) {
    if (n == cap) {
      if (cap > ((size_t)256 << 20)) { /* artifacts are far below this */
        free(b);
        close(fd);
        errno = EFBIG;
        return NULL;
      }
      cap *= 2;
      b = realloc(b, cap + 1);
    }
    ssize_t r = read(fd, b + n, cap - n);
    if (r < 0) {
      if (errno == EINTR) continue;
      free(b);
      close(fd);
      return NULL;
    }
    if (r == 0) break;
    n += (size_t)r;
  }
  close(fd);
  b[n] = 0;
  *len = n;
  return b;
}
#endif

/* ------------------------------------------------------------------ event loop */
static void fire_timers(void) {
  double now = now_ms();
  if (next_timer < 0 || now < next_timer) return;
  JSValue fn = JS_GetPropertyStr(ctx, rt_api, "fireTimer");
  /* at most as many timers as are due now; each one is a macrotask with its own microtask checkpoint */
  for (int i = 0; i < 1000 && next_timer >= 0 && next_timer <= now; i++) {
    JSValue arg = JS_NewFloat64(ctx, now);
    enter_js();
    JSValue r = JS_Call(ctx, fn, JS_UNDEFINED, 1, &arg);
    if (JS_IsException(r)) report_exception();
    else JS_FreeValue(ctx, r);
    run_jobs();
  }
  JS_FreeValue(ctx, fn);
}

static void deliver_stdin(void) {
  static uint8_t buf[64 << 10];
  ssize_t n = read(0, buf, sizeof buf);
  if (n < 0 && (errno == EINTR || errno == EAGAIN)) return;
  JSValue arg;
  JSValue fn;
  if (n < 0) {
    reading = 0;
    arg = JS_NewError(ctx);
    JS_DefinePropertyValueStr(ctx, arg, "message", JS_NewString(ctx, strerror(errno)), JS_PROP_CONFIGURABLE | JS_PROP_WRITABLE);
    fn = on_error;
  } else if (n == 0) {
    reading = 0;
    arg = JS_NULL;
    fn = on_data;
  } else {
    arg = JS_NewUint8ArrayCopy(ctx, buf, (size_t)n);
    fn = on_data;
  }
  enter_js();
  JSValue r = JS_Call(ctx, fn, JS_UNDEFINED, 1, &arg);
  JS_FreeValue(ctx, arg);
  if (JS_IsException(r)) report_exception();
  else JS_FreeValue(ctx, r);
  run_jobs();
}

static void event_loop(void) {
  for (;;) {
    tsbox_progress(); /* wasm: tells the launcher's epoch watchdog that the loop turns */
    run_jobs();
    fire_timers();
    int alive = ref_timers > 0 || (reading && read_ref);
    if (!alive) return;
    int timeout = -1;
    if (next_timer >= 0) {
      double d = next_timer - now_ms();
      timeout = d <= 0 ? 0 : d > 2e9 ? 2000000000 : (int)(d + 0.999);
    }
    struct pollfd pf = {.fd = 0, .events = POLLIN};
    int pr = poll(&pf, reading ? 1 : 0, timeout);
    if (pr < 0) {
      if (errno == EINTR) continue;
      err_str("tsbox-js: poll failed\n");
      _exit(70);
    }
    if (pr > 0 && reading) {
      if (pf.revents & POLLNVAL) {
        reading = 0;
        JSValue arg = JS_NULL;
        enter_js();
        JSValue r = JS_Call(ctx, on_data, JS_UNDEFINED, 1, &arg);
        if (JS_IsException(r)) report_exception();
        else JS_FreeValue(ctx, r);
      } else if (pf.revents & (POLLIN | POLLHUP | POLLERR)) {
        deliver_stdin();
      }
    }
  }
}

/* ------------------------------------------------------------------ setup */
static JSContext *new_context(JSRuntime *r) {
  JSContext *c = JS_NewContextRaw(r);
  if (!c) return NULL;
  if (JS_AddIntrinsicBaseObjects(c) || JS_AddIntrinsicDate(c) || JS_AddIntrinsicEval(c) || JS_AddIntrinsicRegExp(c) ||
      JS_AddIntrinsicJSON(c) || JS_AddIntrinsicProxy(c) || JS_AddIntrinsicMapSet(c) || JS_AddIntrinsicTypedArrays(c) ||
      JS_AddIntrinsicPromise(c) || JS_AddIntrinsicBigInt(c) || JS_AddIntrinsicWeakRef(c) || JS_AddIntrinsicAToB(c) ||
      JS_AddIntrinsicDOMException(c) || JS_AddPerformance(c)) {
    JS_FreeContext(c);
    return NULL;
  }
  return c;
}

static _Noreturn void usage(void) {
  err_str("usage: tsbox-js [--heap-mib N] [--stack-kib N] [--timer-res-us N] [--max-block-ms N] <artifact.js> <sid> [<params>]\n"
          "       tsbox-js --idle-ms N\n"
          "       tsbox-js --version\n");
  _exit(2);
}

static long num_arg(const char *s) {
  char *e;
  long v = strtol(s, &e, 10);
  if (!*s || *e || v < 0) usage();
  return v;
}

int main(int argc, char **argv) {
  long heap_mib = 512, stack_kib = 0, idle_ms = -1, res_us = 100;
  int i = 1;
  for (; i < argc && strncmp(argv[i], "--", 2) == 0; i++) {
    const char *a = argv[i];
    if (strcmp(a, "--") == 0) {
      i++;
      break;
    }
    if (strcmp(a, "--version") == 0) {
      printf("tsbox-js %s (quickjs-ng %s)\n", TSBOX_JS_VERSION, JS_GetVersion());
      return 0;
    }
    if (i + 1 >= argc) usage();
    if (strcmp(a, "--heap-mib") == 0) heap_mib = num_arg(argv[++i]);
    else if (strcmp(a, "--stack-kib") == 0) stack_kib = num_arg(argv[++i]);
    else if (strcmp(a, "--idle-ms") == 0) idle_ms = num_arg(argv[++i]);
    else if (strcmp(a, "--timer-res-us") == 0) res_us = num_arg(argv[++i]);
    else if (strcmp(a, "--max-block-ms") == 0) max_block_ms = num_arg(argv[++i]);
    else usage();
  }
  if (idle_ms < 0 && argc - i < 2) usage();
  if (heap_mib < 8) heap_mib = 8;
  heap_limit = (size_t)heap_mib << 20;
  timer_res_ms = res_us > 0 ? (double)res_us / 1000.0 : 0;

  /* stack limit for JS recursion: below the real stack with a safety margin */
#ifdef __wasi__
  size_t js_stack = stack_kib ? (size_t)stack_kib << 10 : (size_t)(TSBOX_WASM_STACK - (256 << 10));
#else
  size_t js_stack;
  if (stack_kib) js_stack = (size_t)stack_kib << 10;
  else {
    struct rlimit rl;
    size_t avail = (size_t)8 << 20;
    if (getrlimit(RLIMIT_STACK, &rl) == 0 && rl.rlim_cur != RLIM_INFINITY && rl.rlim_cur < avail) avail = rl.rlim_cur;
    js_stack = avail > ((size_t)1 << 20) ? avail - (512 << 10) : avail / 2;
  }
#endif

  rt = JS_NewRuntime2(&alloc_fns, NULL);
  if (!rt) heap_exceeded();
  JS_SetMaxStackSize(rt, js_stack);
  JS_SetCanBlock(rt, false); /* Atomics.wait throws */
  JS_SetModuleLoaderFunc(rt, NULL, module_loader, NULL);
  JS_SetHostPromiseRejectionTracker(rt, rejection_tracker, NULL);
  JS_SetInterruptHandler(rt, interrupt_handler, NULL);
  ctx = new_context(rt);
  if (!ctx) heap_exceeded();

  /* runtime.js: (function(native, config) { ... return api; }) */
  JSValue fobj = JS_ReadObject(ctx, qjsc_runtime, qjsc_runtime_size, JS_READ_OBJ_BYTECODE);
  if (JS_IsException(fobj)) goto fatal;
  JSValue factory = JS_EvalFunction(ctx, fobj);
  if (JS_IsException(factory)) goto fatal;
  JSValue native = JS_NewObjectProto(ctx, JS_NULL);
  JS_SetPropertyFunctionList(ctx, native, native_funcs, sizeof native_funcs / sizeof native_funcs[0]);
  JSValue config = JS_NewObjectProto(ctx, JS_NULL);
  JSValue args = JS_NewArray(ctx);
  if (idle_ms < 0) {
    JS_SetPropertyUint32(ctx, args, 0, JS_NewString(ctx, argv[i + 1]));
    if (argc - i >= 3) JS_SetPropertyUint32(ctx, args, 1, JS_NewString(ctx, argv[i + 2]));
  }
  JS_SetPropertyStr(ctx, config, "args", args);
  char rtname[64];
  snprintf(rtname, sizeof rtname, "quickjs-ng %s", JS_GetVersion());
  JS_SetPropertyStr(ctx, config, "name", JS_NewString(ctx, rtname));
  JS_SetPropertyStr(ctx, config, "timerRes", JS_NewFloat64(ctx, timer_res_ms));
  JSValue cargs[2] = {native, config};
  rt_api = JS_Call(ctx, factory, JS_UNDEFINED, 2, cargs);
  JS_FreeValue(ctx, factory);
  JS_FreeValue(ctx, native);
  JS_FreeValue(ctx, config);
  if (JS_IsException(rt_api)) goto fatal;

  if (idle_ms >= 0) {
    char src[64];
    snprintf(src, sizeof src, "setTimeout(() => {}, %ld)", idle_ms);
    JSValue r = JS_Eval(ctx, src, strlen(src), "<idle>", JS_EVAL_TYPE_GLOBAL);
    if (JS_IsException(r)) goto fatal;
    JS_FreeValue(ctx, r);
  } else {
    const char *path = argv[i];
    size_t len;
    char *src = read_file(path, &len);
    if (!src) {
      err_str("tsbox-js: cannot read the artifact: ");
      err_str(strerror(errno));
      err_str("\n");
      return 66;
    }
    enter_js();
    JSValue m = JS_Eval(ctx, src, len, path, JS_EVAL_TYPE_MODULE | JS_EVAL_FLAG_COMPILE_ONLY);
    free(src);
    if (JS_IsException(m)) {
      report_exception();
    } else {
      JSModuleDef *md = JS_VALUE_GET_PTR(m);
      JSValue meta = JS_GetImportMeta(ctx, md);
      if (!JS_IsException(meta)) {
        JS_DefinePropertyValueStr(ctx, meta, "url", JS_NewString(ctx, "file:///artifact.js"), JS_PROP_C_W_E);
        JS_DefinePropertyValueStr(ctx, meta, "main", JS_TRUE, JS_PROP_C_W_E);
      }
      JS_FreeValue(ctx, meta);
      enter_js();
      JSValue p = JS_EvalFunction(ctx, m);
      if (JS_IsException(p)) report_exception();
      else module_promise = p; /* kept: identifies a rejected top-level evaluation */
    }
  }

  event_loop();

  JSValue un = JS_GetPropertyStr(ctx, rt_api, "unload");
  enter_js();
  JSValue r = JS_Call(ctx, un, JS_UNDEFINED, 0, NULL);
  if (JS_IsException(r)) report_exception();
  run_jobs();
  fflush(stdout);
  _exit(exit_code & 0xFF);

fatal: {
  JSValue e = JS_GetException(ctx);
  const char *s = JS_ToCString(ctx, e);
  err_str("tsbox-js: runtime initialisation failed: ");
  err_str(s ? s : "?");
  err_str("\n");
  JSValue st = JS_IsObject(e) ? JS_GetPropertyStr(ctx, e, "stack") : JS_UNDEFINED;
  const char *ss = JS_IsString(st) ? JS_ToCString(ctx, st) : NULL;
  if (ss) {
    err_str(ss);
    err_str("\n");
  }
  return 70;
}
}

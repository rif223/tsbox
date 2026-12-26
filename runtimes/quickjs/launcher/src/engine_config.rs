// Engine configuration shared by the AOT compiler (build time) and the launcher (run time): settings that are
// baked into the .cwasm must match, otherwise Module::deserialize refuses the file.
use wasmtime::Config;

pub const MAX_WASM_STACK: usize = 40 << 20;
#[allow(dead_code)]
pub const WASM_THREAD_STACK: usize = 64 << 20;

pub fn base_config() -> Config {
    let mut c = Config::new();
    // only what QuickJS compiled by wasi-sdk needs; no threads, no shared memory, no GC proposal
    // wasm threads: the "threads" cargo feature is not built in, so the proposal cannot be enabled at all
    c.wasm_multi_memory(false);
    c.wasm_memory64(false);
    // CPU control: epoch checks are compiled into loops and calls (cheap); the launcher only ticks the
    // epoch when --max-block-ms is given.
    c.epoch_interruption(true);
    // machine stack for wasm frames. QuickJS checks its own (shadow) stack in linear memory, but one shadow byte
    // costs ~4 machine-stack bytes: 7.75 MiB shadow limit (TSBOX_WASM_STACK - 256 KiB) needs ~31 MiB. The guest
    // runs on a thread with WASM_THREAD_STACK (main.rs), so 40 MiB keeps the guest's catchable RangeError first
    // and the wasm StackOverflow trap only as a backstop.
    c.max_wasm_stack(MAX_WASM_STACK);
    // no async/fibers are used, but wasmtime 51 checks max_wasm_stack <= async_stack_size regardless
    c.async_stack_size(MAX_WASM_STACK);
    c
}

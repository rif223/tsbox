//! Build-time AOT compiler: tsbox-js.wasm -> tsbox-js.cwasm with the launcher's engine configuration.
//!   tsbox-js-aot <in.wasm> <out.cwasm>
#[path = "../../launcher/src/engine_config.rs"]
mod engine_config;

fn main() -> wasmtime::Result<()> {
    let a: Vec<String> = std::env::args().collect();
    if a.len() != 3 {
        eprintln!("usage: tsbox-js-aot <in.wasm> <out.cwasm>");
        std::process::exit(2);
    }
    let mut cfg = engine_config::base_config();
    cfg.cranelift_opt_level(wasmtime::OptLevel::Speed);
    // An explicit target: without it Cranelift uses every feature of the build machine's CPU (AVX-512 on a CI
    // runner), and the launcher refuses the module on a CPU without them. x86-64-v2 runs on any current server.
    cfg.target("x86_64-unknown-linux-gnu")?;
    for f in ["has_sse3", "has_ssse3", "has_cmpxchg16b", "has_sse41", "has_sse42", "has_popcnt"] {
        // SAFETY: CPU features only; the launcher checks them against the host when it loads the module.
        unsafe { cfg.cranelift_flag_enable(f) };
    }
    let engine = wasmtime::Engine::new(&cfg)?;
    let wasm = std::fs::read(&a[1])?;
    let out = engine.precompile_module(&wasm)?;
    std::fs::write(&a[2], out)?;
    Ok(())
}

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
    let engine = wasmtime::Engine::new(&cfg)?;
    let wasm = std::fs::read(&a[1])?;
    let out = engine.precompile_module(&wasm)?;
    std::fs::write(&a[2], out)?;
    Ok(())
}

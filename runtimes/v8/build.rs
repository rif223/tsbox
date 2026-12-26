// Embeds the startup snapshot given in TSBOX_SNAPSHOT (made by `tsbox-js --make-snapshot`).
// Without it an empty file is embedded and the glue layer is evaluated at every start.
fn main() {
  // glibc compat shims (see glibc_compat.c)
  println!("cargo:rerun-if-changed=glibc_compat.c");
  // linked as object files (not an archive), so the definitions are present whatever the link order
  for o in cc::Build::new().file("glibc_compat.c").flag("-std=c11").flag("-U_GNU_SOURCE").compile_intermediates() {
    println!("cargo:rustc-link-arg-bins={}", o.display());
  }
  let out = std::path::PathBuf::from(std::env::var("OUT_DIR").unwrap()).join("snapshot.bin");
  println!("cargo:rerun-if-env-changed=TSBOX_SNAPSHOT");
  println!("cargo:rerun-if-env-changed=TSBOX_JITLESS");
  match std::env::var("TSBOX_SNAPSHOT") {
    Ok(p) if !p.is_empty() => {
      println!("cargo:rerun-if-changed={p}");
      std::fs::copy(&p, &out).expect("TSBOX_SNAPSHOT not readable");
    }
    _ => std::fs::write(&out, b"").unwrap(),
  }
  println!("cargo:rerun-if-changed=boot.js");
}

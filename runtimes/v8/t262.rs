//! test262 host (only in the separate test build, cargo feature "t262"; the production binary has none of this:
//! no file reads after the artifact, no module loading). Same V8 library, flags and glue layer as tsbox-js.
//!
//!   tsbox-js-t262 --t262 <script.js> [--t262-module <test.mjs>]
//!
//! <script.js> is a classic script (harness + test for script tests, harness only for module tests).
//! Output on stdout: whatever the test prints (print), plus one of
//!   T262:PARSE <ErrorName>      the script/module did not compile
//!   T262:RESOLVE <ErrorName>    module linking failed
//!   T262:THROW <ErrorName>: msg uncaught exception (script, module evaluation, callbacks)
//! Exit code 0 when nothing was thrown.

use crate::*;
use std::collections::HashMap;

thread_local! {
  static MODS: RefCell<HashMap<String, v8::Global<v8::Module>>> = RefCell::new(HashMap::new());
  static MOD_PATH: RefCell<HashMap<i32, String>> = RefCell::new(HashMap::new());
}

fn err_name(scope: &mut v8::PinScope, e: v8::Local<v8::Value>) -> String {
  if let Ok(o) = v8::Local::<v8::Object>::try_from(e) {
    let k = v8::String::new(scope, "constructor").unwrap();
    if let Some(c) = o.get(scope, k.into()) {
      if let Ok(c) = v8::Local::<v8::Object>::try_from(c) {
        let n = v8::String::new(scope, "name").unwrap();
        if let Some(n) = c.get(scope, n.into()) {
          return n.to_rust_string_lossy(scope);
        }
      }
    }
  }
  "?".into()
}

fn out(s: &str) {
  write_all_fd(1, s.as_bytes());
  write_all_fd(1, b"\n");
}

fn n_print(scope: &mut v8::PinScope, a: v8::FunctionCallbackArguments, _rv: v8::ReturnValue<v8::Value>) {
  let s = a.get(0).to_rust_string_lossy(scope);
  out(&s);
}

fn n_eval_script(scope: &mut v8::PinScope, a: v8::FunctionCallbackArguments, mut rv: v8::ReturnValue<v8::Value>) {
  let Some(src) = a.get(0).to_string(scope) else { return };
  if let Some(s) = v8::Script::compile(scope, src, None) {
    if let Some(v) = s.run(scope) {
      rv.set(v);
    }
  }
}

fn n_detach(scope: &mut v8::PinScope, a: v8::FunctionCallbackArguments, _rv: v8::ReturnValue<v8::Value>) {
  match v8::Local::<v8::ArrayBuffer>::try_from(a.get(0)) {
    Ok(ab) => {
      let _ = ab.detach(None);
    }
    Err(_) => throw_type(scope, "not an ArrayBuffer"),
  }
}

fn n_create_realm(scope: &mut v8::PinScope, _a: v8::FunctionCallbackArguments, mut rv: v8::ReturnValue<v8::Value>) {
  let ctx = v8::Context::new(scope, Default::default());
  // same security token as the creating realm, otherwise every cross-realm property access throws "no access"
  let tok = scope.get_current_context().get_security_token(scope);
  ctx.set_security_token(tok);
  let g = {
    let scope = &mut v8::ContextScope::new(scope, ctx);
    let r = install(scope);
    v8::Global::new(scope, r)
  };
  let r = v8::Local::new(scope, &g);
  rv.set(r.into());
}

const PRELUDE: &str = r#"(function (N) {
  const g = globalThis;
  const r = {
    global: g,
    evalScript: (s) => N.evalScript(s),
    detachArrayBuffer: (b) => N.detach(b),
    createRealm: () => N.createRealm(),
    gc: undefined,
    agent: undefined,
  };
  Object.defineProperty(g, "$262", { value: r, writable: true, configurable: true });
  Object.defineProperty(g, "print", { value: N.print, writable: true, configurable: true });
  Object.defineProperty(g, "__t262dyn", { value: (p, ns) => p.then(() => ns), configurable: true });
  return r;
})"#;

/// Installs print and $262 in the current context; returns $262.
fn install<'s>(scope: &mut v8::PinScope<'s, '_>) -> v8::Local<'s, v8::Value> {
  let n = v8::Object::new(scope);
  let fns: [(&str, v8::FunctionCallback); 4] = {
    use v8::MapFnTo;
    [("print", n_print.map_fn_to()), ("evalScript", n_eval_script.map_fn_to()), ("detach", n_detach.map_fn_to()), ("createRealm", n_create_realm.map_fn_to())]
  };
  for (k, f) in fns {
    let f = v8::Function::builder_raw(f).build(scope).unwrap();
    let k = v8::String::new(scope, k).unwrap();
    n.set(scope, k.into(), f.into());
  }
  let src = v8::String::new(scope, PRELUDE).unwrap();
  let f = v8::Script::compile(scope, src, None).unwrap().run(scope).unwrap();
  let f = v8::Local::<v8::Function>::try_from(f).unwrap();
  let undef = v8::undefined(scope);
  f.call(scope, undef.into(), &[n.into()]).unwrap()
}

fn resolve_path(spec: &str, referrer: &str) -> String {
  let base = std::path::Path::new(referrer).parent().unwrap_or(std::path::Path::new("/"));
  let p = if spec.starts_with('/') { std::path::PathBuf::from(spec) } else { base.join(spec) };
  std::fs::canonicalize(&p).map(|x| x.to_string_lossy().into_owned()).unwrap_or_else(|_| p.to_string_lossy().into_owned())
}

fn load_module<'s>(scope: &mut v8::PinScope<'s, '_>, path: &str) -> Option<v8::Local<'s, v8::Module>> {
  if let Some(m) = MODS.with(|m| m.borrow().get(path).cloned()) {
    return Some(v8::Local::new(scope, &m));
  }
  let src = match std::fs::read_to_string(path) {
    Ok(s) => s,
    Err(e) => {
      throw_type(scope, &format!("cannot load module {path}: {e}"));
      return None;
    }
  };
  let code = v8::String::new(scope, &src)?;
  let name = v8::String::new(scope, path)?;
  let origin = v8::ScriptOrigin::new(scope, name.into(), 0, 0, false, 1, None, false, false, true, None);
  let mut source = v8::script_compiler::Source::new(code, Some(&origin));
  let m = v8::script_compiler::compile_module(scope, &mut source)?;
  let g = v8::Global::new(scope, m);
  MODS.with(|x| x.borrow_mut().insert(path.to_string(), g));
  MOD_PATH.with(|x| x.borrow_mut().insert(m.get_identity_hash().get(), path.to_string()));
  Some(m)
}

fn t262_resolve<'s>(
  context: v8::Local<'s, v8::Context>,
  specifier: v8::Local<'s, v8::String>,
  _attrs: v8::Local<'s, v8::FixedArray>,
  referrer: v8::Local<'s, v8::Module>,
) -> Option<v8::Local<'s, v8::Module>> {
  v8::callback_scope!(unsafe scope, context);
  let spec = specifier.to_rust_string_lossy(scope);
  let refp = MOD_PATH.with(|x| x.borrow().get(&referrer.get_identity_hash().get()).cloned()).unwrap_or_default();
  let p = resolve_path(&spec, &refp);
  let m = load_module(scope, &p)?;
  // escape the handle out of this callback scope
  let g = v8::Global::new(scope, m);
  Some(v8::Local::new(scope, &g))
}

pub fn t262_dynamic_import<'s>(
  scope: &mut v8::PinScope<'s, '_>,
  _host_defined_options: v8::Local<'s, v8::Data>,
  resource_name: v8::Local<'s, v8::Value>,
  specifier: v8::Local<'s, v8::String>,
  _import_attributes: v8::Local<'s, v8::FixedArray>,
) -> Option<v8::Local<'s, v8::Promise>> {
  let spec = specifier.to_rust_string_lossy(scope);
  let refp = resource_name.to_rust_string_lossy(scope);
  let p = resolve_path(&spec, &refp);
  let resolver = v8::PromiseResolver::new(scope)?;
  let result = {
    v8::tc_scope!(let tc, scope);
    let r = (|| {
      let m = load_module(tc, &p)?;
      if m.get_status() == v8::ModuleStatus::Uninstantiated {
        m.instantiate_module(tc, t262_resolve)?;
      }
      let ev = m.evaluate(tc)?;
      let ns = m.get_module_namespace();
      let ctx = tc.get_current_context();
      let k = v8::String::new(tc, "__t262dyn").unwrap();
      let f = ctx.global(tc).get(tc, k.into())?;
      let f = v8::Local::<v8::Function>::try_from(f).ok()?;
      let undef = v8::undefined(tc);
      f.call(tc, undef.into(), &[ev, ns])
    })();
    match r {
      Some(v) => Ok(v8::Global::new(tc, v)),
      None => Err(tc.exception().map(|e| v8::Global::new(tc, e))),
    }
  };
  match result {
    Ok(v) => {
      let v = v8::Local::new(scope, &v);
      resolver.resolve(scope, v);
    }
    Err(e) => {
      let e = match e {
        Some(e) => v8::Local::new(scope, &e),
        None => v8::undefined(scope).into(),
      };
      resolver.reject(scope, e);
    }
  }
  Some(resolver.get_promise(scope))
}

pub fn run(scope: &mut v8::PinScope, init: v8::Local<v8::Function>, script: &str, module: Option<&str>) -> i32 {
  // glue init (host object), then hide it: uncaught errors are reported in the test262 format
  let arr = v8::Array::new(scope, 0);
  let ver = v8::String::new(scope, "t262").unwrap();
  let undef = v8::undefined(scope);
  init.call(scope, undef.into(), &[arr.into(), ver.into()]);
  install(scope);
  let hook = r#"(() => { const h = globalThis.__tsboxHost; delete globalThis.__tsboxHost;
    h.onUncaught((k, e) => { if (k === "error") { print("T262:THROW " + (e?.constructor?.name ?? typeof e) + ": " + (e?.message ?? e)); h.exit(1); } }); })()"#;
  let s = v8::String::new(scope, hook).unwrap();
  v8::Script::compile(scope, s, None).unwrap().run(scope).unwrap();

  let src = match std::fs::read_to_string(script) {
    Ok(s) => s,
    Err(e) => {
      out(&format!("T262:HOST cannot read {script}: {e}"));
      return 70;
    }
  };
  let code = v8::String::new(scope, &src).unwrap();
  // script origin = the test file (env T262_NAME), so that import() of fixtures resolves relative to the test
  let abs = std::env::var("T262_NAME").unwrap_or_else(|_| resolve_path(script, "/"));
  let name = v8::String::new(scope, &abs).unwrap();
  let origin = v8::ScriptOrigin::new(scope, name.into(), 0, 0, false, 0, None, false, false, false, None);
  let res: Result<(), String> = {
    v8::tc_scope!(let tc, scope);
    match v8::Script::compile(tc, code, Some(&origin)) {
      None => Err(format!("T262:PARSE {}", tc.exception().map(|e| err_name(tc, e)).unwrap_or_default())),
      Some(s) => match s.run(tc) {
        Some(_) => Ok(()),
        None => {
          let e = tc.exception();
          Err(match e {
            Some(e) => {
              let n = err_name(tc, e);
              format!("T262:THROW {n}: {}", e.to_rust_string_lossy(tc))
            }
            None => "T262:THROW terminated".into(),
          })
        }
      },
    }
  };
  if let Err(m) = res {
    out(&m);
    return 1;
  }
  if let Some(mp) = module {
    let p = resolve_path(mp, "/");
    let r: Result<Option<v8::Global<v8::Promise>>, String> = {
      v8::tc_scope!(let tc, scope);
      match load_module(tc, &p) {
        None => Err(format!("T262:PARSE {}", tc.exception().map(|e| err_name(tc, e)).unwrap_or_default())),
        Some(m) => match m.instantiate_module(tc, t262_resolve) {
          None => {
            let n = tc.exception().map(|e| err_name(tc, e)).unwrap_or_default();
            // a module that fails to parse while linking is still a parse error
            Err(format!("T262:RESOLVE {n}"))
          }
          Some(_) => match m.evaluate(tc) {
            None => Err(format!("T262:THROW {}", tc.exception().map(|e| err_name(tc, e)).unwrap_or_default())),
            Some(v) => Ok(v8::Local::<v8::Promise>::try_from(v).ok().map(|p| v8::Global::new(tc, p))),
          },
        },
      }
    };
    match r {
      Err(m) => {
        out(&m);
        return 1;
      }
      Ok(p) => st(|s| s.main_promise = p),
    }
  }
  let code = event_loop(scope);
  code
}

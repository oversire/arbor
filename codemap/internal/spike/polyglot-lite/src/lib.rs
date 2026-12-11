//! Slim FFI crate for the scanner spike. It exports four symbols with the ABI of polyglot-sql-ffi.
use std::ffi::{CStr, CString};
use std::os::raw::c_char;
use std::ptr;

use polyglot_sql::dialects::Dialect;
use polyglot_sql::{analyze_query, AnalyzeQueryOptions};

#[repr(C)]
pub struct PolyglotResult {
    data: *mut c_char,
    error: *mut c_char,
    status: i32,
}

const OK: i32 = 0;
const PARSE: i32 = 1;
const INVALID: i32 = 5;
const SERIAL: i32 = 6;
const INTERNAL: i32 = 99;

fn cstr(s: String) -> *mut c_char {
    let bytes: Vec<u8> = s.into_bytes().into_iter().filter(|b| *b != 0).collect();
    CString::new(bytes).map(CString::into_raw).unwrap_or(ptr::null_mut())
}

fn ok(s: String) -> PolyglotResult {
    PolyglotResult { data: cstr(s), error: ptr::null_mut(), status: OK }
}

fn fail(status: i32, s: String) -> PolyglotResult {
    PolyglotResult { data: ptr::null_mut(), error: cstr(s), status }
}

fn arg(p: *const c_char, name: &str) -> Result<String, PolyglotResult> {
    if p.is_null() {
        return Err(fail(INVALID, format!("{name} must not be NULL")));
    }
    unsafe { CStr::from_ptr(p) }
        .to_str()
        .map(str::to_string)
        .map_err(|_| fail(INVALID, format!("{name} must be valid UTF-8")))
}

fn guard(f: impl FnOnce() -> PolyglotResult + std::panic::UnwindSafe) -> PolyglotResult {
    std::panic::catch_unwind(f).unwrap_or_else(|_| fail(INTERNAL, "internal panic".to_string()))
}

#[no_mangle]
pub extern "C" fn polyglot_version() -> *const c_char {
    concat!(env!("CARGO_PKG_VERSION"), "\0").as_ptr() as *const c_char
}

#[no_mangle]
pub extern "C" fn polyglot_free_string(s: *mut c_char) {
    if !s.is_null() {
        unsafe { drop(CString::from_raw(s)) };
    }
}

#[no_mangle]
pub extern "C" fn polyglot_parse(sql: *const c_char, dialect: *const c_char) -> PolyglotResult {
    guard(|| {
        let sql = match arg(sql, "sql") { Ok(v) => v, Err(r) => return r };
        let name = match arg(dialect, "dialect") { Ok(v) => v, Err(r) => return r };
        let Some(d) = Dialect::get_by_name(&name) else {
            return fail(INVALID, format!("Unknown dialect: {name}"));
        };
        match d.parse(&sql) {
            Ok(ex) => match serde_json::to_string(&ex) {
                Ok(j) => ok(j),
                Err(e) => fail(SERIAL, e.to_string()),
            },
            Err(e) => fail(PARSE, e.to_string()),
        }
    })
}

#[no_mangle]
pub extern "C" fn polyglot_analyze_query(sql: *const c_char, options: *const c_char) -> PolyglotResult {
    guard(|| {
        let sql = match arg(sql, "sql") { Ok(v) => v, Err(r) => return r };
        let opts = match arg(options, "options_json") { Ok(v) => v, Err(r) => return r };
        let opts: AnalyzeQueryOptions = match serde_json::from_str(&opts) {
            Ok(o) => o,
            Err(e) => return fail(SERIAL, format!("Invalid analyze_query options JSON: {e}")),
        };
        match analyze_query(&sql, opts) {
            Ok(r) => match serde_json::to_string(&r) {
                Ok(j) => ok(j),
                Err(e) => fail(SERIAL, e.to_string()),
            },
            Err(e) => fail(PARSE, e.to_string()),
        }
    })
}

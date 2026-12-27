//! CLIProxyAPI v1. The host owns the table and releases each returned buffer once.
use super::Observer;
use std::ffi::{CStr, c_char, c_int, c_void};
use std::sync::Mutex;

static ACTIVE: Mutex<Option<Observer>> = Mutex::new(None);

#[repr(C)]
struct Buffer {
    ptr: *mut u8,
    len: usize,
}

#[repr(C)]
pub struct Plugin {
    version: u32,
    call: unsafe extern "C" fn(*const c_char, *const u8, usize, *mut Buffer) -> c_int,
    release: unsafe extern "C" fn(*mut u8, usize),
    shutdown: extern "C" fn(),
}

/// # Safety
/// The proxy supplies writable storage for its v1 plugin table.
#[unsafe(no_mangle)]
pub unsafe extern "C" fn cliproxy_plugin_init(_: *mut c_void, p: *mut Plugin) -> c_int {
    if p.is_null() {
        return 1;
    }
    unsafe {
        p.write(Plugin { version: 1, call, release, shutdown });
    }
    0
}

unsafe extern "C" fn release(ptr: *mut u8, len: usize) {
    if !ptr.is_null() {
        unsafe {
            drop(Box::from_raw(std::ptr::slice_from_raw_parts_mut(ptr, len)));
        }
    }
}

fn replace(next: Option<Observer>) {
    let old = std::mem::replace(&mut *ACTIVE.lock().unwrap_or_else(|e| e.into_inner()), next);
    if let Some(old) = old {
        old.stop();
    }
}

extern "C" fn shutdown() {
    replace(None);
}

unsafe extern "C" fn call(
    method: *const c_char,
    data: *const u8,
    size: usize,
    out: *mut Buffer,
) -> c_int {
    if method.is_null() || out.is_null() {
        return 1;
    }
    const OK: &str = r#"{"ok":true,"result":{}}"#;
    let response = match unsafe { CStr::from_ptr(method) }.to_bytes() {
        b"plugin.register" | b"plugin.reconfigure" => match Observer::start() {
            Some(next) => {
                replace(Some(next));
                r#"{"ok":true,"result":{"schema_version":1,"metadata":{"Name":"rig-hub","Version":"1.0.0","Author":"Argus","GitHubRepository":"https://github.com/Aquitano/aqt-rig","ConfigFields":[]},"capabilities":{"usage_plugin":true}}}"#
            }
            None => {
                r#"{"ok":false,"error":{"code":"configuration","message":"Set RIG_HUB_URL and RIG_HUB_OBSERVER_TOKEN_FILE for rig-hub"}}"#
            }
        },
        b"plugin.shutdown" => {
            shutdown();
            OK
        }
        b"usage.handle" => {
            if let Some(observer) = ACTIVE.lock().unwrap_or_else(|e| e.into_inner()).as_ref() {
                let raw = if data.is_null() || size > 1 << 20 {
                    &[]
                } else {
                    unsafe { std::slice::from_raw_parts(data, size) }
                };
                observer.record(raw);
            }
            OK
        }
        _ => {
            r#"{"ok":false,"error":{"code":"unknown_method","message":"Unsupported observer method"}}"#
        }
    };
    let ptr = Box::into_raw(Box::<[u8]>::from(response.as_bytes())).cast();
    unsafe {
        out.write(Buffer { ptr, len: response.len() });
    }
    0
}

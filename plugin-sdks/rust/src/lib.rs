// Minimal Tier-1 Rust WASM plugin template for Oblivion CMS (wasm32-wasip1).
// Build: cargo build --target wasm32-wasip1 --release

use std::alloc::{alloc, Layout};
use std::slice;

#[link(wasm_import_module = "oblivion")]
extern "C" {
    fn host_log(level: i32, ptr: *const u8, len: i32);
}

#[no_mangle]
pub extern "C" fn oblivion_alloc(size: i32) -> *mut u8 {
    if size <= 0 {
        return std::ptr::null_mut();
    }
    let layout = Layout::from_size_align(size as usize, 1).unwrap();
    unsafe { alloc(layout) }
}

#[no_mangle]
pub extern "C" fn oblivion_handle(kind: i32, ptr: *const u8, len: i32) -> i64 {
    let msg = b"hello from rust plugin";
    unsafe { host_log(0, msg.as_ptr(), msg.len() as i32) };

    if kind == 1 {
        let resp = br#"{"status":200,"body":{"ok":true,"lang":"rust"}}"#;
        let out_ptr = oblivion_alloc(resp.len() as i32);
        unsafe {
            std::ptr::copy_nonoverlapping(resp.as_ptr(), out_ptr, resp.len());
        }
        return ((out_ptr as i64) << 32) | (resp.len() as i64);
    }
    // Echo input for filters/actions when not transformed.
    let _input = if len > 0 && !ptr.is_null() {
        unsafe { slice::from_raw_parts(ptr, len as usize) }
    } else {
        &[]
    };
    ((ptr as i64) << 32) | (len as i64)
}

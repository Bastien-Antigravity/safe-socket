// =============================================================================
// ESSENTIAL PROCESS:
// Rust wrapper crate for safe-socket, providing idiomatic Rust types, RAII
// handle lifecycle (Drop), framed I/O, and FFI bindings to libsafesocket.
//
// DATA FLOW:
// 1. Input: Socket addresses, configuration parameters, and byte buffers.
// 2. Logic: Interacts with libsafesocket C ABI via libloading dynamic symbols.
// 3. Output: SafeSocket connections and read/write frame results.
//
// KEY PARAMETERS:
// - profile_name: TCP handshake identity profile name.
// - address: Target host:port socket address string.
// =============================================================================

use libc::{c_char, c_int, c_uchar};
use std::collections::HashMap;
use std::ffi::{CStr, CString};
use std::sync::{Mutex, OnceLock};
use libloading::{Library, Symbol};

fn get_or_load_library(path: &str) -> Result<&'static Library, Box<dyn std::error::Error>> {
    static LIB_CACHE: OnceLock<Mutex<HashMap<String, &'static Library>>> = OnceLock::new();
    let cache = LIB_CACHE.get_or_init(|| Mutex::new(HashMap::new()));
    let mut map = cache.lock().unwrap();
    if let Some(&lib) = map.get(path) {
        return Ok(lib);
    }
    let lib = Box::leak(Box::new(unsafe { Library::new(path)? }));
    map.insert(path.to_string(), lib);
    Ok(lib)
}

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum WriteStatus {
    Ok = 0,
    NotSent = 1,
    DeliveryUnknown = 2,
}

#[derive(Debug, Clone)]
pub struct SafeSocketWriteError {
    pub status: WriteStatus,
    pub bytes_written: usize,
    pub message: String,
}

impl std::fmt::Display for SafeSocketWriteError {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        write!(f, "{:?} ({} bytes): {}", self.status, self.bytes_written, self.message)
    }
}

impl std::error::Error for SafeSocketWriteError {}

pub struct SafeSocket {
    lib: &'static Library,
    handle: i32,
}

pub struct SafeSocketConnection {
    lib: &'static Library,
    handle: i32,
}

#[derive(Debug, Clone)]
pub struct SocketConfig {
    pub public_ip: String,
    pub deadline_ms: i32,
    pub heartbeat_interval_ms: i32,
    pub handshake_timeout_ms: i32,
    pub cert_file: String,
    pub key_file: String,
    pub ca_file: String,
    pub tls_mode: String,
    pub verify_client: Option<bool>,
}

impl Default for SocketConfig {
    fn default() -> Self {
        SocketConfig {
            public_ip: "".to_string(),
            deadline_ms: 0,
            heartbeat_interval_ms: 0,
            handshake_timeout_ms: 0,
            cert_file: "".to_string(),
            key_file: "".to_string(),
            ca_file: "".to_string(),
            tls_mode: "".to_string(),
            verify_client: None,
        }
    }
}

impl SafeSocket {
    pub fn new(profile_name: &str, address: &str, config: Option<SocketConfig>, socket_type: &str, auto_connect: bool, lib_path: &str) -> Result<Self, Box<dyn std::error::Error>> {
        // Prioritize LIBSAFESOCKET_PATH environment variable if defined
        let env_path = std::env::var("LIBSAFESOCKET_PATH");
        let resolved_path = match &env_path {
            Ok(path) if !path.is_empty() => path.as_str(),
            _ => lib_path,
        };

        // Cache the leaked Library handle once per resolved_path so repeated socket creations
        // do not re-load or leak duplicate Library descriptors.
        let lib = get_or_load_library(resolved_path)?;
        let config = config.unwrap_or_default();

        let profile_c = CString::new(profile_name)?;
        let address_c = CString::new(address)?;
        let public_ip_c = CString::new(config.public_ip)?;
        let socket_type_c = CString::new(socket_type)?;

        type CreateWithTLSFn = unsafe extern "C" fn(
            *const c_char,
            *const c_char,
            *const c_char,
            *const c_char,
            *const c_char,
            *const c_char,
            *const c_char,
            c_int,
            c_int,
            c_int,
            c_int,
            *const c_char,
            c_int,
        ) -> i32;

        let handle = unsafe {
            if let Ok(func) = lib.get::<CreateWithTLSFn>(b"SafeSocket_CreateWithTLS") {
                let cert_c = CString::new(config.cert_file)?;
                let key_c = CString::new(config.key_file)?;
                let ca_c = CString::new(config.ca_file)?;
                let mode_c = CString::new(config.tls_mode)?;
                let verify_int = match config.verify_client {
                    None => -1,
                    Some(true) => 1,
                    Some(false) => 0,
                };
                func(
                    profile_c.as_ptr(),
                    address_c.as_ptr(),
                    public_ip_c.as_ptr(),
                    cert_c.as_ptr(),
                    key_c.as_ptr(),
                    ca_c.as_ptr(),
                    mode_c.as_ptr(),
                    verify_int,
                    config.handshake_timeout_ms,
                    config.deadline_ms,
                    config.heartbeat_interval_ms,
                    socket_type_c.as_ptr(),
                    if auto_connect { 1 } else { 0 },
                )
            } else {
                let func: Symbol<unsafe extern "C" fn(*const c_char, *const c_char, *const c_char, *const c_char, c_int, c_int, c_int, c_int) -> i32> =
                    lib.get(b"SafeSocket_CreateExtended")?;
                func(
                    profile_c.as_ptr(),
                    address_c.as_ptr(),
                    public_ip_c.as_ptr(),
                    socket_type_c.as_ptr(),
                    config.handshake_timeout_ms,
                    config.deadline_ms,
                    config.heartbeat_interval_ms,
                    if auto_connect { 1 } else { 0 },
                )
            }
        };

        if handle == -1 {
            let err_func: Symbol<unsafe extern "C" fn() -> *const c_char> = unsafe { lib.get(b"SafeSocket_GetSocketError")? };
            let err_ptr = unsafe { err_func() };
            let err_msg = if err_ptr.is_null() { "Unknown error".to_string() } else { unsafe { CStr::from_ptr(err_ptr).to_string_lossy().into_owned() } };
            return Err(err_msg.into());
        }

        Ok(SafeSocket { lib, handle })
    }

    pub fn open(&self) -> Result<(), Box<dyn std::error::Error>> {
        unsafe {
            let func: Symbol<unsafe extern "C" fn(i32) -> i32> = self.lib.get(b"SafeSocket_Open")?;
            if func(self.handle) == -1 {
                return Err(self.get_last_error().into());
            }
        }
        Ok(())
    }

    pub fn close(&mut self) -> Result<(), Box<dyn std::error::Error>> {
        if self.handle != -1 {
            unsafe {
                let func: Symbol<unsafe extern "C" fn(i32) -> i32> = self.lib.get(b"SafeSocket_Close")?;
                if func(self.handle) == -1 {
                    return Err(self.get_last_error().into());
                }
                self.handle = -1;
            }
        }
        Ok(())
    }

    pub fn send(&self, data: &[u8]) -> Result<(), Box<dyn std::error::Error>> {
        self.send_with_outcome(data)
            .map(|_| ())
            .map_err(|e| Box::new(e) as Box<dyn std::error::Error>)
    }

    pub fn send_with_outcome(&self, data: &[u8]) -> Result<usize, SafeSocketWriteError> {
        type SendExFn = unsafe extern "C" fn(i32, *const c_uchar, c_int, *mut c_int, *mut c_int) -> i32;
        unsafe {
            let ptr = if data.is_empty() { std::ptr::null() } else { data.as_ptr() as *const c_uchar };
            if let Ok(func) = self.lib.get::<SendExFn>(b"SafeSocket_SendEx") {
                let mut out_written: c_int = 0;
                let mut out_status: c_int = WriteStatus::NotSent as c_int;
                let rc = func(self.handle, ptr, data.len() as c_int, &mut out_written, &mut out_status);
                if rc == 0 {
                    return Ok(out_written.max(0) as usize);
                }
                let status = match out_status {
                    2 => WriteStatus::DeliveryUnknown,
                    _ => WriteStatus::NotSent,
                };
                return Err(SafeSocketWriteError {
                    status,
                    bytes_written: out_written.max(0) as usize,
                    message: self.get_last_error(),
                });
            }
            let func: Symbol<unsafe extern "C" fn(i32, *const c_uchar, c_int) -> i32> = self
                .lib
                .get(b"SafeSocket_Send")
                .map_err(|e| SafeSocketWriteError {
                    status: WriteStatus::NotSent,
                    bytes_written: 0,
                    message: e.to_string(),
                })?;
            let n = func(self.handle, ptr, data.len() as c_int);
            if n == -1 {
                let msg = self.get_last_error();
                let status = if msg.contains("DELIVERY_UNKNOWN") {
                    WriteStatus::DeliveryUnknown
                } else {
                    WriteStatus::NotSent
                };
                return Err(SafeSocketWriteError {
                    status,
                    bytes_written: 0,
                    message: msg,
                });
            }
            Ok(n.max(0) as usize)
        }
    }

    pub fn receive(&self, max_length: i32) -> Result<Vec<u8>, Box<dyn std::error::Error>> {
        if max_length < 0 {
            return Err("invalid negative max_length".into());
        }
        unsafe {
            let func: Symbol<unsafe extern "C" fn(i32, *mut c_uchar, c_int) -> i32> = self.lib.get(b"SafeSocket_Receive")?;
            let mut buffer = vec![0u8; max_length as usize];
            let ptr = if buffer.is_empty() { std::ptr::null_mut() } else { buffer.as_mut_ptr() as *mut c_uchar };
            let n = func(self.handle, ptr, max_length);
            if n == -1 {
                return Err(self.get_last_error().into());
            }
            buffer.truncate(n as usize);
            Ok(buffer)
        }
    }

    pub fn listen(&self) -> Result<(), Box<dyn std::error::Error>> {
        unsafe {
            let func: Symbol<unsafe extern "C" fn(i32) -> i32> = self.lib.get(b"SafeSocket_Listen")?;
            if func(self.handle) == -1 {
                return Err(self.get_last_error().into());
            }
        }
        Ok(())
    }

    pub fn accept(&self) -> Result<SafeSocketConnection, Box<dyn std::error::Error>> {
        unsafe {
            let func: Symbol<unsafe extern "C" fn(i32) -> i32> = self.lib.get(b"SafeSocket_Accept")?;
            let conn_handle = func(self.handle);
            if conn_handle == -1 {
                return Err(self.get_last_error().into());
            }
            Ok(SafeSocketConnection { lib: self.lib, handle: conn_handle })
        }
    }

    pub fn set_deadline(&self, seconds: f64) -> Result<(), Box<dyn std::error::Error>> {
        unsafe {
            let func: Symbol<unsafe extern "C" fn(i32, f64) -> i32> = self.lib.get(b"SafeSocket_SetDeadline")?;
            if func(self.handle, seconds) == -1 {
                return Err(self.get_last_error().into());
            }
        }
        Ok(())
    }

    pub fn set_idle_timeout(&self, seconds: f64) -> Result<(), Box<dyn std::error::Error>> {
        unsafe {
            let func: Symbol<unsafe extern "C" fn(i32, f64) -> i32> = self.lib.get(b"SafeSocket_SetIdleTimeout")?;
            if func(self.handle, seconds) == -1 {
                return Err(self.get_last_error().into());
            }
        }
        Ok(())
    }

    fn get_last_error(&self) -> String {
        unsafe {
            let func: Symbol<unsafe extern "C" fn() -> *const c_char> = self.lib.get(b"SafeSocket_GetSocketError").unwrap();
            let ptr = func();
            if ptr.is_null() { "Unknown error".to_string() } else { CStr::from_ptr(ptr).to_string_lossy().into_owned() }
        }
    }
}

impl Drop for SafeSocket {
    fn drop(&mut self) {
        let _ = self.close();
    }
}

impl SafeSocketConnection {
    pub fn send(&self, data: &[u8]) -> Result<i32, Box<dyn std::error::Error>> {
        self.send_with_outcome(data)
            .map(|n| n as i32)
            .map_err(|e| Box::new(e) as Box<dyn std::error::Error>)
    }

    pub fn send_with_outcome(&self, data: &[u8]) -> Result<usize, SafeSocketWriteError> {
        type SendExFn = unsafe extern "C" fn(i32, *const c_uchar, c_int, *mut c_int, *mut c_int) -> i32;
        unsafe {
            let ptr = if data.is_empty() { std::ptr::null() } else { data.as_ptr() as *const c_uchar };
            if let Ok(func) = self.lib.get::<SendExFn>(b"SafeSocket_SendEx") {
                let mut out_written: c_int = 0;
                let mut out_status: c_int = WriteStatus::NotSent as c_int;
                let rc = func(self.handle, ptr, data.len() as c_int, &mut out_written, &mut out_status);
                if rc == 0 {
                    return Ok(out_written.max(0) as usize);
                }
                let status = match out_status {
                    2 => WriteStatus::DeliveryUnknown,
                    _ => WriteStatus::NotSent,
                };
                return Err(SafeSocketWriteError {
                    status,
                    bytes_written: out_written.max(0) as usize,
                    message: self.get_last_error(),
                });
            }
            let func: Symbol<unsafe extern "C" fn(i32, *const c_uchar, c_int) -> i32> = self
                .lib
                .get(b"SafeSocket_Send")
                .map_err(|e| SafeSocketWriteError {
                    status: WriteStatus::NotSent,
                    bytes_written: 0,
                    message: e.to_string(),
                })?;
            let n = func(self.handle, ptr, data.len() as c_int);
            if n == -1 {
                let msg = self.get_last_error();
                let status = if msg.contains("DELIVERY_UNKNOWN") {
                    WriteStatus::DeliveryUnknown
                } else {
                    WriteStatus::NotSent
                };
                return Err(SafeSocketWriteError {
                    status,
                    bytes_written: 0,
                    message: msg,
                });
            }
            Ok(n.max(0) as usize)
        }
    }

    pub fn receive(&self, max_length: i32) -> Result<Vec<u8>, Box<dyn std::error::Error>> {
        if max_length < 0 {
            return Err("invalid negative max_length".into());
        }
        unsafe {
            let func: Symbol<unsafe extern "C" fn(i32, *mut c_uchar, c_int) -> i32> = self.lib.get(b"SafeSocket_Receive")?;
            let mut buffer = vec![0u8; max_length as usize];
            let ptr = if buffer.is_empty() { std::ptr::null_mut() } else { buffer.as_mut_ptr() as *mut c_uchar };
            let n = func(self.handle, ptr, max_length);
            if n == -1 {
                return Err(self.get_last_error().into());
            }
            buffer.truncate(n as usize);
            Ok(buffer)
        }
    }

    pub fn close(&mut self) -> Result<(), Box<dyn std::error::Error>> {
        if self.handle != -1 {
            unsafe {
                let func: Symbol<unsafe extern "C" fn(i32) -> i32> = self.lib.get(b"SafeSocket_Close")?;
                if func(self.handle) == -1 {
                    return Err(self.get_last_error().into());
                }
                self.handle = -1;
            }
        }
        Ok(())
    }

    pub fn set_deadline(&self, seconds: f64) -> Result<(), Box<dyn std::error::Error>> {
        unsafe {
            let func: Symbol<unsafe extern "C" fn(i32, f64) -> i32> = self.lib.get(b"SafeSocket_SetDeadline")?;
            if func(self.handle, seconds) == -1 {
                return Err(self.get_last_error().into());
            }
        }
        Ok(())
    }

    pub fn set_idle_timeout(&self, seconds: f64) -> Result<(), Box<dyn std::error::Error>> {
        unsafe {
            let func: Symbol<unsafe extern "C" fn(i32, f64) -> i32> = self.lib.get(b"SafeSocket_SetIdleTimeout")?;
            if func(self.handle, seconds) == -1 {
                return Err(self.get_last_error().into());
            }
        }
        Ok(())
    }

    fn get_last_error(&self) -> String {
        unsafe {
            let func: Symbol<unsafe extern "C" fn() -> *const c_char> = self.lib.get(b"SafeSocket_GetSocketError").unwrap();
            let ptr = func();
            if ptr.is_null() { "Unknown error".to_string() } else { CStr::from_ptr(ptr).to_string_lossy().into_owned() }
        }
    }
}

impl Drop for SafeSocketConnection {
    fn drop(&mut self) {
        let _ = self.close();
    }
}

//-----------------------------------------------------------------------------------------------

#[cfg(test)]
mod tests {
    use super::*;
    use std::net::TcpListener;
    use std::path::PathBuf;
    use std::thread;

    fn default_lib_path() -> String {
        let ext = if cfg!(target_os = "macos") {
            "dylib"
        } else if cfg!(target_os = "windows") {
            "dll"
        } else {
            "so"
        };
        let mut p = PathBuf::from(env!("CARGO_MANIFEST_DIR"));
        p.pop();
        p.push("libsafesocket");
        p.push(format!("libsafesocket.{ext}"));
        p.to_string_lossy().into_owned()
    }

    #[test]
    fn test_abi_echo_negative_length_and_empty_send() {
        let lib_path = default_lib_path();
        let probe = TcpListener::bind("127.0.0.1:0").expect("bind ephemeral port");
        let addr = probe.local_addr().expect("local addr").to_string();
        drop(probe);

        let srv = SafeSocket::new("tcp-hello:rs-srv", &addr, None, "server", true, &lib_path)
            .expect("create server");

        let addr_clone = addr.clone();
        let lib_clone = lib_path.clone();
        let client_handle = thread::spawn(move || {
            let cli = SafeSocket::new("tcp-hello:rs-cli", &addr_clone, None, "client", true, &lib_clone)
                .expect("create client");
            // Negative receive capacity must fail cleanly without usize wrap panic
            assert!(cli.receive(-1).is_err());
            // Invalid NaN timeout must fail cleanly
            assert!(cli.set_idle_timeout(f64::NAN).is_err());
            // Empty payload (heartbeat frame) must not segfault
            cli.send(&[]).expect("empty send");
            cli.send(b"rust-abi-payload").expect("send payload");
            let reply = cli.receive(1024).expect("receive reply");
            assert_eq!(reply, b"rust-abi-ack");
        });

        let conn = srv.accept().expect("accept client");
        assert!(conn.receive(-5).is_err());
        let received = conn.receive(1024).expect("server receive");
        assert_eq!(received, b"rust-abi-payload");
        conn.send(b"rust-abi-ack").expect("server send");

        client_handle.join().expect("client thread");
    }
}

// =============================================================================
// ESSENTIAL PROCESS:
// Rust wrapper crate for safe-socket, providing idiomatic Rust types, RAII
// handle lifecycle (Drop), cached FFI symbol resolution, dynamic ReceiveAlloc,
// and 3-state write outcome semantics over libsafesocket.
//
// DATA FLOW:
// 1. Input: Socket addresses, configuration parameters, and byte buffers.
// 2. Logic: Resolves libsafesocket C ABI function pointers once per loaded library,
//    delegates shared I/O through SocketHandle, and frees allocated buffers via RAII.
// 3. Output: SafeSocket / SafeSocketConnection handles and framed read/write results.
//
// KEY PARAMETERS:
// - profile_name: Socket profile and optional identity (e.g. "tcp-hello:my-svc").
// - address: Target host:port socket address or SHM file path.
// =============================================================================

use libc::{c_char, c_int, c_uchar};
use libloading::Library;
use std::collections::HashMap;
use std::ffi::{CStr, CString};
use std::sync::{Mutex, OnceLock};

//-----------------------------------------------------------------------------------------------

type CreateExtendedFn = unsafe extern "C" fn(
    *const c_char,
    *const c_char,
    *const c_char,
    *const c_char,
    c_int,
    c_int,
    c_int,
    c_int,
) -> i32;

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

type HandleOpFn = unsafe extern "C" fn(i32) -> i32;
type SendFn = unsafe extern "C" fn(i32, *const c_uchar, c_int) -> i32;
type SendExFn = unsafe extern "C" fn(i32, *const c_uchar, c_int, *mut c_int, *mut c_int) -> i32;
type ReceiveFn = unsafe extern "C" fn(i32, *mut c_uchar, c_int) -> i32;
type ReceiveAllocFn = unsafe extern "C" fn(i32, *mut *mut c_uchar) -> i32;
type FreeBufferFn = unsafe extern "C" fn(*mut c_uchar);
type SetTimeoutFn = unsafe extern "C" fn(i32, f64) -> i32;
type GetErrorFn = unsafe extern "C" fn() -> *const c_char;

struct LoadedLibrary {
    // Kept alive for the lifetime of the process so cached function pointers stay valid.
    _lib: Library,
    create_extended: CreateExtendedFn,
    create_with_tls: Option<CreateWithTLSFn>,
    open: HandleOpFn,
    close: HandleOpFn,
    send: SendFn,
    send_ex: Option<SendExFn>,
    receive: ReceiveFn,
    receive_alloc: Option<ReceiveAllocFn>,
    free_buffer: Option<FreeBufferFn>,
    listen: HandleOpFn,
    accept: HandleOpFn,
    set_deadline: SetTimeoutFn,
    set_idle_timeout: SetTimeoutFn,
    get_error: GetErrorFn,
}

fn get_or_load_library(path: &str) -> Result<&'static LoadedLibrary, Box<dyn std::error::Error>> {
    static LIB_CACHE: OnceLock<Mutex<HashMap<String, &'static LoadedLibrary>>> = OnceLock::new();
    let cache = LIB_CACHE.get_or_init(|| Mutex::new(HashMap::new()));
    let mut map = cache.lock().unwrap();
    if let Some(&api) = map.get(path) {
        return Ok(api);
    }

    let loaded = unsafe {
        let lib = Library::new(path)?;
        let create_extended = *lib.get::<CreateExtendedFn>(b"SafeSocket_CreateExtended")?;
        let create_with_tls = lib
            .get::<CreateWithTLSFn>(b"SafeSocket_CreateWithTLS")
            .ok()
            .map(|s| *s);
        let open = *lib.get::<HandleOpFn>(b"SafeSocket_Open")?;
        let close = *lib.get::<HandleOpFn>(b"SafeSocket_Close")?;
        let send = *lib.get::<SendFn>(b"SafeSocket_Send")?;
        let send_ex = lib.get::<SendExFn>(b"SafeSocket_SendEx").ok().map(|s| *s);
        let receive = *lib.get::<ReceiveFn>(b"SafeSocket_Receive")?;
        let receive_alloc = lib
            .get::<ReceiveAllocFn>(b"SafeSocket_ReceiveAlloc")
            .ok()
            .map(|s| *s);
        let free_buffer = lib
            .get::<FreeBufferFn>(b"SafeSocket_FreeBuffer")
            .ok()
            .map(|s| *s);
        let listen = *lib.get::<HandleOpFn>(b"SafeSocket_Listen")?;
        let accept = *lib.get::<HandleOpFn>(b"SafeSocket_Accept")?;
        let set_deadline = *lib.get::<SetTimeoutFn>(b"SafeSocket_SetDeadline")?;
        let set_idle_timeout = *lib.get::<SetTimeoutFn>(b"SafeSocket_SetIdleTimeout")?;
        let get_error = *lib.get::<GetErrorFn>(b"SafeSocket_GetSocketError")?;

        Box::leak(Box::new(LoadedLibrary {
            _lib: lib,
            create_extended,
            create_with_tls,
            open,
            close,
            send,
            send_ex,
            receive,
            receive_alloc,
            free_buffer,
            listen,
            accept,
            set_deadline,
            set_idle_timeout,
            get_error,
        }))
    };

    map.insert(path.to_string(), loaded);
    Ok(loaded)
}

fn read_last_error(api: &'static LoadedLibrary) -> String {
    unsafe {
        let ptr = (api.get_error)();
        if ptr.is_null() {
            "Unknown error".to_string()
        } else {
            CStr::from_ptr(ptr).to_string_lossy().into_owned()
        }
    }
}

struct AllocBufferGuard {
    ptr: *mut c_uchar,
    free_fn: FreeBufferFn,
}

impl Drop for AllocBufferGuard {
    fn drop(&mut self) {
        if !self.ptr.is_null() {
            unsafe { (self.free_fn)(self.ptr) };
        }
    }
}

//-----------------------------------------------------------------------------------------------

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

//-----------------------------------------------------------------------------------------------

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
            public_ip: String::new(),
            deadline_ms: 0,
            heartbeat_interval_ms: 0,
            handshake_timeout_ms: 0,
            cert_file: String::new(),
            key_file: String::new(),
            ca_file: String::new(),
            tls_mode: String::new(),
            verify_client: None,
        }
    }
}

//-----------------------------------------------------------------------------------------------

struct SocketHandle {
    api: &'static LoadedLibrary,
    handle: i32,
}

impl SocketHandle {
    fn send_with_outcome(&self, data: &[u8]) -> Result<usize, SafeSocketWriteError> {
        let ptr = if data.is_empty() {
            std::ptr::null()
        } else {
            data.as_ptr() as *const c_uchar
        };
        unsafe {
            if let Some(send_ex) = self.api.send_ex {
                let mut out_written: c_int = 0;
                let mut out_status: c_int = WriteStatus::NotSent as c_int;
                let rc = send_ex(
                    self.handle,
                    ptr,
                    data.len() as c_int,
                    &mut out_written,
                    &mut out_status,
                );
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
                    message: read_last_error(self.api),
                });
            }
            let n = (self.api.send)(self.handle, ptr, data.len() as c_int);
            if n == -1 {
                let msg = read_last_error(self.api);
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

    fn receive_alloc(&self) -> Result<Vec<u8>, Box<dyn std::error::Error>> {
        let (recv_alloc, free_buf) = match (self.api.receive_alloc, self.api.free_buffer) {
            (Some(r), Some(f)) => (r, f),
            _ => return self.receive_bounded(65535),
        };
        unsafe {
            let mut out_ptr: *mut c_uchar = std::ptr::null_mut();
            let n = recv_alloc(self.handle, &mut out_ptr);
            if n == -1 {
                return Err(read_last_error(self.api).into());
            }
            let _guard = AllocBufferGuard {
                ptr: out_ptr,
                free_fn: free_buf,
            };
            if n == 0 || out_ptr.is_null() {
                return Ok(Vec::new());
            }
            let slice = std::slice::from_raw_parts(out_ptr as *const u8, n as usize);
            Ok(slice.to_vec())
        }
    }

    fn receive_bounded(&self, max_length: i32) -> Result<Vec<u8>, Box<dyn std::error::Error>> {
        if max_length < 0 {
            return Err("invalid negative max_length".into());
        }
        unsafe {
            let mut buffer = vec![0u8; max_length as usize];
            let ptr = if buffer.is_empty() {
                std::ptr::null_mut()
            } else {
                buffer.as_mut_ptr() as *mut c_uchar
            };
            let n = (self.api.receive)(self.handle, ptr, max_length);
            if n == -1 {
                return Err(read_last_error(self.api).into());
            }
            buffer.truncate(n as usize);
            Ok(buffer)
        }
    }

    fn receive(&self, max_length: i32) -> Result<Vec<u8>, Box<dyn std::error::Error>> {
        if max_length < 0 {
            return Err("invalid negative max_length".into());
        }
        if max_length == 0 {
            return self.receive_alloc();
        }
        self.receive_bounded(max_length)
    }

    fn close(&mut self) -> Result<(), Box<dyn std::error::Error>> {
        if self.handle != -1 {
            let h = self.handle;
            self.handle = -1;
            unsafe {
                if (self.api.close)(h) == -1 {
                    return Err(read_last_error(self.api).into());
                }
            }
        }
        Ok(())
    }

    fn set_deadline(&self, seconds: f64) -> Result<(), Box<dyn std::error::Error>> {
        unsafe {
            if (self.api.set_deadline)(self.handle, seconds) == -1 {
                return Err(read_last_error(self.api).into());
            }
        }
        Ok(())
    }

    fn set_idle_timeout(&self, seconds: f64) -> Result<(), Box<dyn std::error::Error>> {
        unsafe {
            if (self.api.set_idle_timeout)(self.handle, seconds) == -1 {
                return Err(read_last_error(self.api).into());
            }
        }
        Ok(())
    }
}

impl Drop for SocketHandle {
    fn drop(&mut self) {
        let _ = self.close();
    }
}

//-----------------------------------------------------------------------------------------------

pub struct SafeSocket {
    inner: SocketHandle,
}

pub struct SafeSocketConnection {
    inner: SocketHandle,
}

impl SafeSocket {
    pub fn new(
        profile_name: &str,
        address: &str,
        config: Option<SocketConfig>,
        socket_type: &str,
        auto_connect: bool,
        lib_path: &str,
    ) -> Result<Self, Box<dyn std::error::Error>> {
        let env_path = std::env::var("LIBSAFESOCKET_PATH");
        let resolved_path = match &env_path {
            Ok(path) if !path.is_empty() => path.as_str(),
            _ => lib_path,
        };

        let api = get_or_load_library(resolved_path)?;
        let config = config.unwrap_or_default();

        let profile_c = CString::new(profile_name)?;
        let address_c = CString::new(address)?;
        let public_ip_c = CString::new(config.public_ip)?;
        let socket_type_c = CString::new(socket_type)?;

        let handle = unsafe {
            if let Some(create_tls) = api.create_with_tls {
                let cert_c = CString::new(config.cert_file)?;
                let key_c = CString::new(config.key_file)?;
                let ca_c = CString::new(config.ca_file)?;
                let mode_c = CString::new(config.tls_mode)?;
                let verify_int = match config.verify_client {
                    None => -1,
                    Some(true) => 1,
                    Some(false) => 0,
                };
                create_tls(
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
                (api.create_extended)(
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
            return Err(read_last_error(api).into());
        }

        Ok(SafeSocket {
            inner: SocketHandle { api, handle },
        })
    }

    pub fn open(&self) -> Result<(), Box<dyn std::error::Error>> {
        unsafe {
            if (self.inner.api.open)(self.inner.handle) == -1 {
                return Err(read_last_error(self.inner.api).into());
            }
        }
        Ok(())
    }

    pub fn close(&mut self) -> Result<(), Box<dyn std::error::Error>> {
        self.inner.close()
    }

    pub fn send(&self, data: &[u8]) -> Result<(), Box<dyn std::error::Error>> {
        self.inner
            .send_with_outcome(data)
            .map(|_| ())
            .map_err(|e| Box::new(e) as Box<dyn std::error::Error>)
    }

    pub fn send_with_outcome(&self, data: &[u8]) -> Result<usize, SafeSocketWriteError> {
        self.inner.send_with_outcome(data)
    }

    pub fn receive(&self, max_length: i32) -> Result<Vec<u8>, Box<dyn std::error::Error>> {
        self.inner.receive(max_length)
    }

    pub fn receive_alloc(&self) -> Result<Vec<u8>, Box<dyn std::error::Error>> {
        self.inner.receive_alloc()
    }

    pub fn listen(&self) -> Result<(), Box<dyn std::error::Error>> {
        unsafe {
            if (self.inner.api.listen)(self.inner.handle) == -1 {
                return Err(read_last_error(self.inner.api).into());
            }
        }
        Ok(())
    }

    pub fn accept(&self) -> Result<SafeSocketConnection, Box<dyn std::error::Error>> {
        unsafe {
            let conn_handle = (self.inner.api.accept)(self.inner.handle);
            if conn_handle == -1 {
                return Err(read_last_error(self.inner.api).into());
            }
            Ok(SafeSocketConnection {
                inner: SocketHandle {
                    api: self.inner.api,
                    handle: conn_handle,
                },
            })
        }
    }

    pub fn set_deadline(&self, seconds: f64) -> Result<(), Box<dyn std::error::Error>> {
        self.inner.set_deadline(seconds)
    }

    pub fn set_idle_timeout(&self, seconds: f64) -> Result<(), Box<dyn std::error::Error>> {
        self.inner.set_idle_timeout(seconds)
    }
}

//-----------------------------------------------------------------------------------------------

impl SafeSocketConnection {
    pub fn send(&self, data: &[u8]) -> Result<i32, Box<dyn std::error::Error>> {
        self.inner
            .send_with_outcome(data)
            .map(|n| n as i32)
            .map_err(|e| Box::new(e) as Box<dyn std::error::Error>)
    }

    pub fn send_with_outcome(&self, data: &[u8]) -> Result<usize, SafeSocketWriteError> {
        self.inner.send_with_outcome(data)
    }

    pub fn receive(&self, max_length: i32) -> Result<Vec<u8>, Box<dyn std::error::Error>> {
        self.inner.receive(max_length)
    }

    pub fn receive_alloc(&self) -> Result<Vec<u8>, Box<dyn std::error::Error>> {
        self.inner.receive_alloc()
    }

    pub fn close(&mut self) -> Result<(), Box<dyn std::error::Error>> {
        self.inner.close()
    }

    pub fn set_deadline(&self, seconds: f64) -> Result<(), Box<dyn std::error::Error>> {
        self.inner.set_deadline(seconds)
    }

    pub fn set_idle_timeout(&self, seconds: f64) -> Result<(), Box<dyn std::error::Error>> {
        self.inner.set_idle_timeout(seconds)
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

    #[test]
    fn test_receive_alloc_large_frame_and_cached_symbols() {
        let lib_path = default_lib_path();
        let probe = TcpListener::bind("127.0.0.1:0").expect("bind ephemeral port");
        let addr = probe.local_addr().expect("local addr").to_string();
        drop(probe);

        let large_payload = vec![0x5Au8; 131072]; // 128 KB (> 64KB default buffer)
        let srv = SafeSocket::new("tcp-hello:rs-alloc-srv", &addr, None, "server", true, &lib_path)
            .expect("create server");

        let addr_clone = addr.clone();
        let lib_clone = lib_path.clone();
        let expected_cli = large_payload.clone();
        let client_handle = thread::spawn(move || {
            let cli = SafeSocket::new("tcp-hello:rs-alloc-cli", &addr_clone, None, "client", true, &lib_clone)
                .expect("create client");
            cli.send(&expected_cli).expect("send 128KB frame");
            let echoed = cli.receive(0).expect("receive(0) dynamic ReceiveAlloc");
            assert_eq!(echoed.len(), expected_cli.len());
            assert_eq!(echoed, expected_cli);
        });

        let conn = srv.accept().expect("accept client");
        let received = conn.receive_alloc().expect("server receive_alloc");
        assert_eq!(received.len(), large_payload.len());
        assert_eq!(received, large_payload);
        conn.send(&received).expect("echo 128KB frame");

        client_handle.join().expect("client thread");
    }
}

use std::path::Path;
use std::sync::{Arc, Mutex};
use std::time::{Duration, Instant};

use anyhow::{bail, Result};
use serde::Serialize;
use tokio::sync::watch;

use crate::h264::{split_annex_b, AuSplitter};
use crate::hub::Hub;

#[derive(Debug, Clone, Serialize, Default)]
pub struct CameraState {
    pub running: bool,
    pub device: String,
    pub driver: String,
    pub card: String,
    pub width: u32,
    pub height: u32,
    pub fps: f64,
    pub stalls: u64,
    pub last_error: String,
    pub file_mode: bool,
}

#[derive(Clone)]
pub struct CameraRunner {
    pub device: String,
    pub file: String,
    pub width: u32,
    pub height: u32,
    pub fps: u32,
    pub hub: Arc<Hub>,
    pub state: Arc<Mutex<CameraState>>,
}

impl CameraRunner {
    pub fn new(
        device: String,
        file: String,
        width: u32,
        height: u32,
        fps: u32,
        hub: Arc<Hub>,
    ) -> Self {
        Self {
            device,
            file,
            width,
            height,
            fps,
            hub,
            state: Arc::new(Mutex::new(CameraState::default())),
        }
    }

    pub fn state(&self) -> CameraState {
        self.state.lock().unwrap().clone()
    }

    pub async fn run(self, mut shutdown: watch::Receiver<bool>) {
        if !self.file.is_empty() {
            self.run_file_loop(&mut shutdown).await;
            return;
        }
        #[cfg(target_os = "linux")]
        {
            self.run_v4l2_loop(&mut shutdown).await;
        }
        #[cfg(not(target_os = "linux"))]
        {
            tracing::warn!("V4L2 capture is only supported on Linux; idle until shutdown");
            let _ = shutdown.changed().await;
        }
    }

    async fn run_file_loop(&self, shutdown: &mut watch::Receiver<bool>) {
        let Ok(raw) = std::fs::read(&self.file) else {
            self.state.lock().unwrap().last_error = format!("cannot read {}", self.file);
            return;
        };
        let aus = group_file_aus(&raw);
        if aus.is_empty() {
            self.state.lock().unwrap().last_error = format!("no frames in {}", self.file);
            return;
        }
        {
            let mut st = self.state.lock().unwrap();
            st.running = true;
            st.file_mode = true;
            st.device = self.file.clone();
            st.driver = "file".into();
            st.card = "Annex-B playback".into();
            st.width = self.width;
            st.height = self.height;
            st.fps = self.fps as f64;
        }
        self.hub.new_generation();
        let interval = Duration::from_secs_f64(1.0 / (self.fps.max(1) as f64));
        let mut idx = 0usize;
        loop {
            if *shutdown.borrow() {
                break;
            }
            self.hub.publish(aus[idx].clone(), Instant::now());
            idx = (idx + 1) % aus.len();
            tokio::select! {
                _ = tokio::time::sleep(interval) => {}
                _ = shutdown.changed() => break,
            }
        }
        self.state.lock().unwrap().running = false;
    }

    #[cfg(target_os = "linux")]
    async fn run_v4l2_loop(&self, shutdown: &mut watch::Receiver<bool>) {
        loop {
            if *shutdown.borrow() {
                return;
            }
            let dev_path = if self.device == "auto" {
                detect_h264_device().unwrap_or_else(|| "/dev/video0".into())
            } else {
                self.device.clone()
            };
            let hub = Arc::clone(&self.hub);
            let st = Arc::clone(&self.state);
            let w = self.width;
            let h = self.height;
            let fps = self.fps;
            let sd = shutdown.clone();

            let res = tokio::task::spawn_blocking(move || stream_v4l2(&dev_path, w, h, fps, &hub, &st, sd))
                .await;
            match res {
                Ok(Ok(())) => break,
                Ok(Err(e)) => {
                    tracing::warn!("camera error: {e}; retrying in 2 s");
                    let mut g = self.state.lock().unwrap();
                    g.running = false;
                    g.stalls += 1;
                    g.last_error = e.to_string();
                }
                Err(e) => {
                    tracing::warn!("camera task error: {e}");
                }
            }
            tokio::select! {
                _ = tokio::time::sleep(Duration::from_secs(2)) => {}
                _ = shutdown.changed() => break,
            }
        }
    }
}

pub fn group_file_aus(raw: &[u8]) -> Vec<Vec<Vec<u8>>> {
    let mut sp = AuSplitter::default();
    let mut out = Vec::new();
    for nalu in split_annex_b(raw) {
        if let Some(au) = sp.push(nalu) {
            out.push(au);
        }
    }
    if let Some(last) = sp.flush() {
        out.push(last);
    }
    out
}

#[cfg(target_os = "linux")]
fn detect_h264_device() -> Option<String> {
    for idx in 0..8 {
        let p = format!("/dev/video{idx}");
        if Path::new(&p).exists() {
            if probe_h264(&p) {
                return Some(p);
            }
        }
    }
    None
}

#[cfg(target_os = "linux")]
mod linux_v4l2 {
    use super::*;
    use std::ffi::CString;
    use std::os::raw::{c_int, c_uint, c_ulong, c_void};

    pub const V4L2_BUF_TYPE_VIDEO_CAPTURE: u32 = 1;
    pub const V4L2_MEMORY_MMAP: u32 = 1;
    pub const V4L2_FIELD_ANY: u32 = 0;
    pub const V4L2_CAP_VIDEO_CAPTURE: u32 = 0x0000_0001;
    pub const V4L2_CAP_STREAMING: u32 = 0x0400_0000;
    pub const V4L2_CAP_DEVICE_CAPS: u32 = 0x8000_0000;
    pub const FOURCC_H264: u32 = u32::from_le_bytes(*b"H264");

    // Standard Linux asm-generic ioctl numbers matching kernel 5.4 ARMv7 & x86_64
    const IOC_WRITE: u32 = 1;
    const IOC_READ: u32 = 2;
    const fn ioc(dir: u32, ty: u8, nr: u8, size: usize) -> c_ulong {
        (((dir as u32) << 30)
            | ((size as u32) << 16)
            | ((ty as u32) << 8)
            | (nr as u32)) as c_ulong
    }
    const fn ior(ty: u8, nr: u8, size: usize) -> c_ulong {
        ioc(IOC_READ, ty, nr, size)
    }
    const fn iow(ty: u8, nr: u8, size: usize) -> c_ulong {
        ioc(IOC_WRITE, ty, nr, size)
    }
    const fn iowr(ty: u8, nr: u8, size: usize) -> c_ulong {
        ioc(IOC_READ | IOC_WRITE, ty, nr, size)
    }

    #[repr(C)]
    pub struct V4l2Capability {
        pub driver: [u8; 16],
        pub card: [u8; 32],
        pub bus_info: [u8; 32],
        pub version: u32,
        pub capabilities: u32,
        pub device_caps: u32,
        pub reserved: [u32; 3],
    }

    #[repr(C)]
    pub struct V4l2Fmtdesc {
        pub index: u32,
        pub buf_type: u32,
        pub flags: u32,
        pub description: [u8; 32],
        pub pixelformat: u32,
        pub reserved: [u32; 4],
    }

    #[repr(C)]
    #[derive(Clone, Copy)]
    pub struct V4l2PixFormat {
        pub width: u32,
        pub height: u32,
        pub pixelformat: u32,
        pub field: u32,
        pub bytesperline: u32,
        pub sizeimage: u32,
        pub colorspace: u32,
        pub priv_: u32,
        pub flags: u32,
        pub ycbcr_enc: u32,
        pub quantization: u32,
        pub xfer_func: u32,
    }

    #[repr(C)]
    pub union V4l2FormatFmt {
        pub pix: V4l2PixFormat,
        pub raw_data: [u8; 200],
        pub _align: *const c_void,
    }

    #[repr(C)]
    pub struct V4l2Format {
        pub buf_type: u32,
        pub fmt: V4l2FormatFmt,
    }

    #[repr(C)]
    pub struct V4l2StreamParm {
        pub buf_type: u32,
        pub capability: u32,
        pub capturemode: u32,
        pub tpf_num: u32,
        pub tpf_den: u32,
        pub extendedmode: u32,
        pub readbuffers: u32,
        pub reserved: [u32; 4],
        pub raw_tail: [u8; 200 - 40],
    }

    #[repr(C)]
    pub struct V4l2RequestBuffers {
        pub count: u32,
        pub buf_type: u32,
        pub memory: u32,
        pub capabilities: u32,
        pub reserved: [u32; 1],
    }

    #[repr(C)]
    pub struct V4l2Buffer {
        pub index: u32,
        pub buf_type: u32,
        pub bytesused: u32,
        pub flags: u32,
        pub field: u32,
        pub timestamp: libc::timeval,
        pub timecode: [u8; 16],
        pub sequence: u32,
        pub memory: u32,
        pub m_offset: libc::c_ulong,
        pub length: u32,
        pub reserved2: u32,
        pub request_fd: i32,
    }

    unsafe fn xioctl(fd: c_int, req: c_ulong, arg: *mut c_void) -> Result<()> {
        loop {
            let r = libc::ioctl(fd, req as _, arg);
            if r == 0 {
                return Ok(());
            }
            let err = std::io::Error::last_os_error();
            if err.raw_os_error() == Some(libc::EINTR) {
                continue;
            }
            return Err(err.into());
        }
    }

    fn cstr(b: &[u8]) -> String {
        let len = b.iter().position(|&c| c == 0).unwrap_or(b.len());
        String::from_utf8_lossy(&b[..len]).to_string()
    }

    pub fn probe_h264(path: &str) -> bool {
        let Ok(cpath) = CString::new(path) else {
            return false;
        };
        let fd = unsafe { libc::open(cpath.as_ptr(), libc::O_RDWR | libc::O_NONBLOCK) };
        if fd < 0 {
            return false;
        }
        let mut found = false;
        unsafe {
            let mut cap: V4l2Capability = std::mem::zeroed();
            if xioctl(fd, ior(b'V', 0, std::mem::size_of::<V4l2Capability>()), &mut cap as *mut _ as *mut c_void).is_ok() {
                let caps = if (cap.capabilities & V4L2_CAP_DEVICE_CAPS) != 0 {
                    cap.device_caps
                } else {
                    cap.capabilities
                };
                if (caps & V4L2_CAP_VIDEO_CAPTURE) != 0 && (caps & V4L2_CAP_STREAMING) != 0 {
                    for i in 0..32u32 {
                        let mut desc: V4l2Fmtdesc = std::mem::zeroed();
                        desc.index = i;
                        desc.buf_type = V4L2_BUF_TYPE_VIDEO_CAPTURE;
                        if xioctl(fd, iowr(b'V', 2, std::mem::size_of::<V4l2Fmtdesc>()), &mut desc as *mut _ as *mut c_void).is_err() {
                            break;
                        }
                        if desc.pixelformat == FOURCC_H264 {
                            found = true;
                            break;
                        }
                    }
                }
            }
            libc::close(fd);
        }
        found
    }

    pub fn stream_v4l2(
        path: &str,
        width: u32,
        height: u32,
        fps: u32,
        hub: &Arc<Hub>,
        state: &Arc<Mutex<CameraState>>,
        shutdown: watch::Receiver<bool>,
    ) -> Result<()> {
        let cpath = CString::new(path)?;
        let fd = unsafe { libc::open(cpath.as_ptr(), libc::O_RDWR | libc::O_NONBLOCK) };
        if fd < 0 {
            bail!("open {path}: {}", std::io::Error::last_os_error());
        }

        struct FdGuard(c_int, Vec<(*mut c_void, usize)>, bool);
        impl Drop for FdGuard {
            fn drop(&mut self) {
                unsafe {
                    if self.2 {
                        let mut t = V4L2_BUF_TYPE_VIDEO_CAPTURE as i32;
                        let _ = xioctl(self.0, iow(b'V', 19, std::mem::size_of::<c_int>()), &mut t as *mut _ as *mut c_void);
                    }
                    for &(ptr, len) in &self.1 {
                        libc::munmap(ptr, len);
                    }
                    libc::close(self.0);
                }
            }
        }
        let mut guard = FdGuard(fd, Vec::new(), false);

        unsafe {
            let mut cap: V4l2Capability = std::mem::zeroed();
            xioctl(fd, ior(b'V', 0, std::mem::size_of::<V4l2Capability>()), &mut cap as *mut _ as *mut c_void)?;
            let mut fmt: V4l2Format = std::mem::zeroed();
            fmt.buf_type = V4L2_BUF_TYPE_VIDEO_CAPTURE;
            fmt.fmt.pix = V4l2PixFormat {
                width,
                height,
                pixelformat: FOURCC_H264,
                field: V4L2_FIELD_ANY,
                ..std::mem::zeroed()
            };
            xioctl(fd, iowr(b'V', 5, std::mem::size_of::<V4l2Format>()), &mut fmt as *mut _ as *mut c_void)?;
            if fmt.fmt.pix.pixelformat != FOURCC_H264 {
                bail!("camera {path} rejected H.264 format");
            }
            if fps > 0 {
                let mut sp: V4l2StreamParm = std::mem::zeroed();
                sp.buf_type = V4L2_BUF_TYPE_VIDEO_CAPTURE;
                sp.tpf_num = 1;
                sp.tpf_den = fps;
                let _ = xioctl(fd, iowr(b'V', 22, std::mem::size_of::<V4l2StreamParm>()), &mut sp as *mut _ as *mut c_void);
            }

            let mut rb: V4l2RequestBuffers = std::mem::zeroed();
            rb.count = 4;
            rb.buf_type = V4L2_BUF_TYPE_VIDEO_CAPTURE;
            rb.memory = V4L2_MEMORY_MMAP;
            xioctl(fd, iowr(b'V', 8, std::mem::size_of::<V4l2RequestBuffers>()), &mut rb as *mut _ as *mut c_void)?;
            if rb.count < 2 {
                bail!("camera gave {} mmap buffers", rb.count);
            }

            for idx in 0..rb.count {
                let mut buf: V4l2Buffer = std::mem::zeroed();
                buf.index = idx;
                buf.buf_type = V4L2_BUF_TYPE_VIDEO_CAPTURE;
                buf.memory = V4L2_MEMORY_MMAP;
                xioctl(fd, iowr(b'V', 9, std::mem::size_of::<V4l2Buffer>()), &mut buf as *mut _ as *mut c_void)?;
                let ptr = libc::mmap(
                    std::ptr::null_mut(),
                    buf.length as usize,
                    libc::PROT_READ | libc::PROT_WRITE,
                    libc::MAP_SHARED,
                    fd,
                    buf.m_offset as libc::off_t,
                );
                if ptr == libc::MAP_FAILED {
                    bail!("mmap buffer {idx} failed");
                }
                guard.1.push((ptr, buf.length as usize));
            }

            for idx in 0..rb.count {
                let mut buf: V4l2Buffer = std::mem::zeroed();
                buf.index = idx;
                buf.buf_type = V4L2_BUF_TYPE_VIDEO_CAPTURE;
                buf.memory = V4L2_MEMORY_MMAP;
                xioctl(fd, iowr(b'V', 15, std::mem::size_of::<V4l2Buffer>()), &mut buf as *mut _ as *mut c_void)?;
            }

            let mut st_type = V4L2_BUF_TYPE_VIDEO_CAPTURE as i32;
            xioctl(fd, iow(b'V', 18, std::mem::size_of::<c_int>()), &mut st_type as *mut _ as *mut c_void)?;
            guard.2 = true;

            hub.new_generation();
            {
                let mut st = state.lock().unwrap();
                st.running = true;
                st.file_mode = false;
                st.device = path.into();
                st.driver = cstr(&cap.driver);
                st.card = cstr(&cap.card);
                st.width = fmt.fmt.pix.width;
                st.height = fmt.fmt.pix.height;
                st.fps = fps as f64;
                st.last_error.clear();
            }

            let mut sp = AuSplitter::default();
            loop {
                if *shutdown.borrow() {
                    break;
                }
                let mut pfd = libc::pollfd {
                    fd,
                    events: libc::POLLIN,
                    revents: 0,
                };
                let prc = libc::poll(&mut pfd, 1, 2000);
                if prc < 0 {
                    let err = std::io::Error::last_os_error();
                    if err.raw_os_error() == Some(libc::EINTR) {
                        continue;
                    }
                    bail!("poll: {err}");
                }
                if prc == 0 {
                    bail!("camera stall timeout");
                }
                let mut buf: V4l2Buffer = std::mem::zeroed();
                buf.buf_type = V4L2_BUF_TYPE_VIDEO_CAPTURE;
                buf.memory = V4L2_MEMORY_MMAP;
                if let Err(e) = xioctl(fd, iowr(b'V', 17, std::mem::size_of::<V4l2Buffer>()), &mut buf as *mut _ as *mut c_void) {
                    if e.to_string().contains("EAGAIN") {
                        continue;
                    }
                    return Err(e);
                }
                if (buf.index as usize) < guard.1.len() && (buf.flags & 0x40) == 0 && buf.bytesused > 0 {
                    let (ptr, cap_len) = guard.1[buf.index as usize];
                    let len = (buf.bytesused as usize).min(cap_len);
                    let raw = std::slice::from_raw_parts(ptr as *const u8, len);
                    let nalus = split_annex_b(raw);
                    for nalu in nalus {
                        if let Some(au) = sp.push(nalu) {
                            hub.publish(au, Instant::now());
                        }
                    }
                    if let Some(au) = sp.flush() {
                        hub.publish(au, Instant::now());
                    }
                }
                xioctl(fd, iowr(b'V', 15, std::mem::size_of::<V4l2Buffer>()), &mut buf as *mut _ as *mut c_void)?;
            }
        }
        let _ = std::mem::size_of::<c_uint>();
        Ok(())
    }
}

#[cfg(target_os = "linux")]
use linux_v4l2::{probe_h264, stream_v4l2};

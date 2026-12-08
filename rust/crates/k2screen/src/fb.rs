use std::fs::{File, OpenOptions};
use std::os::unix::io::AsRawFd;
use std::path::Path;
use std::time::{Duration, Instant};

use anyhow::{bail, Context, Result};

const FBIOGET_VSCREENINFO: libc::c_ulong = 0x4600;
const FBIOPUT_VSCREENINFO: libc::c_ulong = 0x4601;
const FBIOGET_FSCREENINFO: libc::c_ulong = 0x4602;
const FBIOPAN_DISPLAY: libc::c_ulong = 0x4606;
const FBIO_WAITFORVSYNC: libc::c_ulong = 0x40044620;

#[repr(C)]
#[derive(Default, Clone, Copy)]
struct FbBitfield {
    offset: u32,
    length: u32,
    msb_right: u32,
}

#[repr(C)]
#[derive(Default, Clone, Copy)]
struct FbVarScreenInfo {
    xres: u32,
    yres: u32,
    xres_virtual: u32,
    yres_virtual: u32,
    xoffset: u32,
    yoffset: u32,
    bits_per_pixel: u32,
    grayscale: u32,
    red: FbBitfield,
    green: FbBitfield,
    blue: FbBitfield,
    transp: FbBitfield,
    nonstd: u32,
    activate: u32,
    height: u32,
    width: u32,
    accel_flags: u32,
    pixclock: u32,
    left_margin: u32,
    right_margin: u32,
    upper_margin: u32,
    lower_margin: u32,
    hsync_len: u32,
    vsync_len: u32,
    sync: u32,
    vmode: u32,
    rotate: u32,
    colorspace: u32,
    reserved: [u32; 4],
}

#[repr(C)]
#[derive(Default, Clone, Copy)]
struct FbFixScreenInfo {
    id: [u8; 16],
    smem_start: libc::c_ulong,
    smem_len: u32,
    fb_type: u32,
    type_aux: u32,
    visual: u32,
    xpanstep: u16,
    ypanstep: u16,
    ywrapstep: u16,
    line_length: u32,
    mmio_start: libc::c_ulong,
    mmio_len: u32,
    accel: u32,
    capabilities: u16,
    reserved: [u16; 2],
}

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub struct Color {
    pub r: u8,
    pub g: u8,
    pub b: u8,
}

impl Color {
    pub const fn rgb(r: u8, g: u8, b: u8) -> Self {
        Self { r, g, b }
    }
}

#[derive(Debug, Clone, Copy)]
pub struct Rect {
    pub x: i32,
    pub y: i32,
    pub w: i32,
    pub h: i32,
}

impl Rect {
    pub fn new(x: i32, y: i32, w: i32, h: i32) -> Self {
        Self { x, y, w, h }
    }

    pub fn contains(&self, px: i32, py: i32) -> bool {
        px >= self.x && px < self.x + self.w && py >= self.y && py < self.y + self.h
    }
}

pub struct Canvas {
    pub width: i32,
    pub height: i32,
    pub pixels: Vec<u32>,
}

impl Canvas {
    pub fn new(width: i32, height: i32) -> Self {
        Self {
            width,
            height,
            pixels: vec![0; (width * height) as usize],
        }
    }

    pub fn clear(&mut self, color: Color) {
        let px = pack_xrgb(color, 16);
        self.pixels.fill(px);
    }

    pub fn set_px(&mut self, x: i32, y: i32, px: u32) {
        if x >= 0 && x < self.width && y >= 0 && y < self.height {
            self.pixels[(y * self.width + x) as usize] = px;
        }
    }

    pub fn fill_rect(&mut self, rect: Rect, color: Color) {
        let px = pack_xrgb(color, 16);
        let x0 = rect.x.max(0);
        let y0 = rect.y.max(0);
        let x1 = (rect.x + rect.w).min(self.width);
        let y1 = (rect.y + rect.h).min(self.height);
        for y in y0..y1 {
            let row = (y * self.width) as usize;
            for x in x0..x1 {
                self.pixels[row + x as usize] = px;
            }
        }
    }

    pub fn stroke_rect(&mut self, rect: Rect, color: Color, thickness: i32) {
        self.fill_rect(Rect::new(rect.x, rect.y, rect.w, thickness), color);
        self.fill_rect(
            Rect::new(rect.x, rect.y + rect.h - thickness, rect.w, thickness),
            color,
        );
        self.fill_rect(Rect::new(rect.x, rect.y, thickness, rect.h), color);
        self.fill_rect(
            Rect::new(rect.x + rect.w - thickness, rect.y, thickness, rect.h),
            color,
        );
    }

    pub fn progress_bar(&mut self, rect: Rect, pct: f64, bg: Color, fg: Color) {
        self.fill_rect(rect, bg);
        let clamped = pct.clamp(0.0, 100.0) / 100.0;
        let fill_w = ((rect.w as f64) * clamped).round() as i32;
        if fill_w > 0 {
            self.fill_rect(Rect::new(rect.x, rect.y, fill_w, rect.h), fg);
        }
    }

    pub fn draw_text(&mut self, x: i32, y: i32, text: &str, color: Color, scale: i32) {
        let px = pack_xrgb(color, 16);
        let s = scale.max(1);
        let mut cursor_x = x;
        for ch in text.chars() {
            let glyph = glyph_5x7(ch);
            for (row_idx, row_bits) in glyph.iter().enumerate() {
                for col_idx in 0..5 {
                    if (row_bits >> (4 - col_idx)) & 1 == 1 {
                        for dy in 0..s {
                            for dx in 0..s {
                                self.set_px(
                                    cursor_x + col_idx * s + dx,
                                    y + (row_idx as i32) * s + dy,
                                    px,
                                );
                            }
                        }
                    }
                }
            }
            cursor_x += 6 * s;
        }
    }
}

fn pack_xrgb(c: Color, red_offset: u32) -> u32 {
    if red_offset == 0 {
        ((c.b as u32) << 16) | ((c.g as u32) << 8) | (c.r as u32)
    } else {
        ((c.r as u32) << 16) | ((c.g as u32) << 8) | (c.b as u32)
    }
}

pub struct FbDevice {
    _file: File,
    ptr: *mut u8,
    map_len: usize,
    pub width: i32,
    pub height: i32,
    stride: usize,
    bpp: u32,
    red_offset: u32,
    var: FbVarScreenInfo,
    double_buffered: bool,
    front_page: usize,
    vsync_supported: bool,
}

unsafe impl Send for FbDevice {}

impl FbDevice {
    pub fn open(path: &Path) -> Result<Self> {
        let file = OpenOptions::new()
            .read(true)
            .write(true)
            .open(path)
            .with_context(|| format!("open framebuffer {}", path.display()))?;
        let fd = file.as_raw_fd();
        let mut var = FbVarScreenInfo::default();
        let mut fix = FbFixScreenInfo::default();
        unsafe {
            if libc::ioctl(fd, FBIOGET_VSCREENINFO as _, &mut var) != 0 {
                bail!("FBIOGET_VSCREENINFO failed");
            }
            if libc::ioctl(fd, FBIOGET_FSCREENINFO as _, &mut fix) != 0 {
                bail!("FBIOGET_FSCREENINFO failed");
            }
        }
        if var.bits_per_pixel != 32 && var.bits_per_pixel != 16 {
            bail!("unsupported framebuffer bpp {}", var.bits_per_pixel);
        }
        if var.yres_virtual < 2 * var.yres {
            let mut try_var = var;
            try_var.yres_virtual = 2 * var.yres;
            unsafe {
                if libc::ioctl(fd, FBIOPUT_VSCREENINFO as _, &mut try_var) == 0 {
                    libc::ioctl(fd, FBIOGET_VSCREENINFO as _, &mut var);
                    libc::ioctl(fd, FBIOGET_FSCREENINFO as _, &mut fix);
                }
            }
        }
        let map_len = fix.smem_len as usize;
        let ptr = unsafe {
            libc::mmap(
                std::ptr::null_mut(),
                map_len,
                libc::PROT_READ | libc::PROT_WRITE,
                libc::MAP_SHARED,
                fd,
                0,
            )
        };
        if ptr == libc::MAP_FAILED {
            bail!("mmap framebuffer failed");
        }
        let page_bytes = (var.yres as usize) * (fix.line_length as usize);
        let double_buffered = var.yres_virtual >= 2 * var.yres && map_len >= 2 * page_bytes;
        let front_page = if double_buffered && var.yoffset >= var.yres {
            1
        } else {
            0
        };
        Ok(Self {
            _file: file,
            ptr: ptr as *mut u8,
            map_len,
            width: var.xres as i32,
            height: var.yres as i32,
            stride: fix.line_length as usize,
            bpp: var.bits_per_pixel,
            red_offset: var.red.offset,
            var,
            double_buffered,
            front_page,
            vsync_supported: true,
        })
    }

    pub fn present(&mut self, canvas: &Canvas) {
        let back_page = if self.double_buffered {
            1 - self.front_page
        } else {
            0
        };
        let page_offset = back_page * (self.height as usize) * self.stride;
        let copy_w = self.width.min(canvas.width) as usize;
        let copy_h = self.height.min(canvas.height) as usize;
        for y in 0..copy_h {
            let row_off = page_offset + y * self.stride;
            let src_row = &canvas.pixels[y * canvas.width as usize..];
            unsafe {
                if self.bpp == 32 {
                    let dst = self.ptr.add(row_off) as *mut u32;
                    if self.red_offset == 0 {
                        for x in 0..copy_w {
                            let c = src_row[x];
                            let r = (c >> 16) & 0xff;
                            let g = (c >> 8) & 0xff;
                            let b = c & 0xff;
                            *dst.add(x) = (b << 16) | (g << 8) | r;
                        }
                    } else {
                        std::ptr::copy_nonoverlapping(src_row.as_ptr(), dst, copy_w);
                    }
                } else {
                    let dst = self.ptr.add(row_off) as *mut u16;
                    for x in 0..copy_w {
                        let c = src_row[x];
                        let r = ((c >> 16) & 0xff) >> 3;
                        let g = ((c >> 8) & 0xff) >> 2;
                        let b = (c & 0xff) >> 3;
                        *dst.add(x) = ((r << 11) | (g << 5) | b) as u16;
                    }
                }
            }
        }
        if self.double_buffered {
            self.var.yoffset = (back_page * self.height as usize) as u32;
            let fd = self._file.as_raw_fd();
            unsafe {
                let _ = libc::ioctl(fd, FBIOPAN_DISPLAY as _, &mut self.var);
                if self.vsync_supported {
                    let mut dummy: u32 = 0;
                    if libc::ioctl(fd, FBIO_WAITFORVSYNC as _, &mut dummy) != 0 {
                        self.vsync_supported = false;
                    }
                }
            }
            self.front_page = back_page;
        }
        if !self.vsync_supported {
            let start = Instant::now();
            let frame_time = Duration::from_micros(16_667);
            if let Some(rem) = frame_time.checked_sub(start.elapsed()) {
                std::thread::sleep(rem.min(Duration::from_millis(16)));
            }
        }
    }
}

impl Drop for FbDevice {
    fn drop(&mut self) {
        if !self.ptr.is_null() {
            unsafe {
                libc::munmap(self.ptr as *mut libc::c_void, self.map_len);
            }
        }
    }
}

fn glyph_5x7(ch: char) -> [u8; 7] {
    match ch.to_ascii_uppercase() {
        'A' => [0x0E, 0x11, 0x11, 0x1F, 0x11, 0x11, 0x11],
        'B' => [0x1E, 0x11, 0x11, 0x1E, 0x11, 0x11, 0x1E],
        'C' => [0x0E, 0x11, 0x10, 0x10, 0x10, 0x11, 0x0E],
        'D' => [0x1C, 0x12, 0x11, 0x11, 0x11, 0x12, 0x1C],
        'E' => [0x1F, 0x10, 0x10, 0x1E, 0x10, 0x10, 0x1F],
        'F' => [0x1F, 0x10, 0x10, 0x1E, 0x10, 0x10, 0x10],
        'G' => [0x0E, 0x11, 0x10, 0x17, 0x11, 0x11, 0x0E],
        'H' => [0x11, 0x11, 0x11, 0x1F, 0x11, 0x11, 0x11],
        'I' => [0x0E, 0x04, 0x04, 0x04, 0x04, 0x04, 0x0E],
        'J' => [0x07, 0x02, 0x02, 0x02, 0x12, 0x12, 0x0C],
        'K' => [0x11, 0x12, 0x14, 0x18, 0x14, 0x12, 0x11],
        'L' => [0x10, 0x10, 0x10, 0x10, 0x10, 0x10, 0x1F],
        'M' => [0x11, 0x1B, 0x15, 0x15, 0x11, 0x11, 0x11],
        'N' => [0x11, 0x19, 0x15, 0x13, 0x11, 0x11, 0x11],
        'O' => [0x0E, 0x11, 0x11, 0x11, 0x11, 0x11, 0x0E],
        'P' => [0x1E, 0x11, 0x11, 0x1E, 0x10, 0x10, 0x10],
        'Q' => [0x0E, 0x11, 0x11, 0x11, 0x15, 0x12, 0x0D],
        'R' => [0x1E, 0x11, 0x11, 0x1E, 0x14, 0x12, 0x11],
        'S' => [0x0F, 0x10, 0x10, 0x0E, 0x01, 0x01, 0x1E],
        'T' => [0x1F, 0x04, 0x04, 0x04, 0x04, 0x04, 0x04],
        'U' => [0x11, 0x11, 0x11, 0x11, 0x11, 0x11, 0x0E],
        'V' => [0x11, 0x11, 0x11, 0x11, 0x11, 0x0A, 0x04],
        'W' => [0x11, 0x11, 0x11, 0x15, 0x15, 0x15, 0x0A],
        'X' => [0x11, 0x11, 0x0A, 0x04, 0x0A, 0x11, 0x11],
        'Y' => [0x11, 0x11, 0x0A, 0x04, 0x04, 0x04, 0x04],
        'Z' => [0x1F, 0x01, 0x02, 0x04, 0x08, 0x10, 0x1F],
        '0' => [0x0E, 0x11, 0x13, 0x15, 0x19, 0x11, 0x0E],
        '1' => [0x04, 0x0C, 0x04, 0x04, 0x04, 0x04, 0x0E],
        '2' => [0x0E, 0x11, 0x01, 0x02, 0x04, 0x08, 0x1F],
        '3' => [0x1E, 0x01, 0x01, 0x0E, 0x01, 0x01, 0x1E],
        '4' => [0x02, 0x06, 0x0A, 0x12, 0x1F, 0x02, 0x02],
        '5' => [0x1F, 0x10, 0x1E, 0x01, 0x01, 0x11, 0x0E],
        '6' => [0x06, 0x08, 0x10, 0x1E, 0x11, 0x11, 0x0E],
        '7' => [0x1F, 0x01, 0x02, 0x04, 0x08, 0x08, 0x08],
        '8' => [0x0E, 0x11, 0x11, 0x0E, 0x11, 0x11, 0x0E],
        '9' => [0x0E, 0x11, 0x11, 0x0F, 0x01, 0x02, 0x0C],
        '.' => [0x00, 0x00, 0x00, 0x00, 0x00, 0x0C, 0x0C],
        ',' => [0x00, 0x00, 0x00, 0x00, 0x00, 0x04, 0x08],
        ':' => [0x00, 0x0C, 0x0C, 0x00, 0x0C, 0x0C, 0x00],
        '-' => [0x00, 0x00, 0x00, 0x1F, 0x00, 0x00, 0x00],
        '+' => [0x00, 0x04, 0x04, 0x1F, 0x04, 0x04, 0x00],
        '/' => [0x01, 0x02, 0x02, 0x04, 0x08, 0x08, 0x10],
        '%' => [0x19, 0x1A, 0x02, 0x04, 0x08, 0x0B, 0x13],
        '(' => [0x02, 0x04, 0x08, 0x08, 0x08, 0x04, 0x02],
        ')' => [0x08, 0x04, 0x02, 0x02, 0x02, 0x04, 0x08],
        '!' => [0x04, 0x04, 0x04, 0x04, 0x04, 0x00, 0x04],
        '_' => [0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x1F],
        ' ' => [0x00; 7],
        _ => [0x00, 0x0E, 0x01, 0x06, 0x04, 0x00, 0x04],
    }
}

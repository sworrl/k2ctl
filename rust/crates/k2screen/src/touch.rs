use std::fs::{File, OpenOptions};
use std::os::unix::fs::OpenOptionsExt;
use std::os::unix::io::AsRawFd;
use std::path::Path;

use anyhow::{Context, Result};

const EV_SYN: u16 = 0x00;
const EV_KEY: u16 = 0x01;
const EV_ABS: u16 = 0x03;
const BTN_TOUCH: u16 = 0x14a;
const ABS_X: u16 = 0x00;
const ABS_Y: u16 = 0x01;
const ABS_MT_TRACKING_ID: u16 = 0x39;
const ABS_MT_POSITION_X: u16 = 0x35;
const ABS_MT_POSITION_Y: u16 = 0x36;

#[repr(C)]
#[derive(Default, Clone, Copy)]
struct InputAbsInfo {
    value: i32,
    minimum: i32,
    maximum: i32,
    fuzz: i32,
    flat: i32,
    resolution: i32,
}

#[repr(C)]
#[derive(Default, Clone, Copy)]
struct InputEvent {
    tv_sec: libc::c_long,
    tv_usec: libc::c_long,
    ev_type: u16,
    code: u16,
    value: i32,
}

fn eviocgabs(axis: u16) -> libc::c_ulong {
    let dir_read = 2u32 << 30;
    let size = (std::mem::size_of::<InputAbsInfo>() as u32) << 16;
    let ty = (b'E' as u32) << 8;
    let nr = 0x40u32 + (axis as u32);
    (dir_read | size | ty | nr) as libc::c_ulong
}

pub fn scale_axis(raw: i32, lo: i32, hi: i32, span: i32) -> i32 {
    if hi <= lo {
        return raw.clamp(0, (span - 1).max(0));
    }
    let scaled = ((raw - lo) as i64) * ((span - 1) as i64) / ((hi - lo) as i64);
    (scaled as i32).clamp(0, (span - 1).max(0))
}

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub struct TouchSample {
    pub x: i32,
    pub y: i32,
    pub down: bool,
}

pub struct TouchDevice {
    file: File,
    ax_min: i32,
    ax_max: i32,
    ay_min: i32,
    ay_max: i32,
    raw_x: i32,
    raw_y: i32,
    down: bool,
    was_down: bool,
    width: i32,
    height: i32,
}

impl TouchDevice {
    pub fn open(path: &Path, width: i32, height: i32) -> Result<Self> {
        let file = OpenOptions::new()
            .read(true)
            .custom_flags(libc::O_NONBLOCK | libc::O_CLOEXEC)
            .open(path)
            .with_context(|| format!("open touch device {}", path.display()))?;
        let fd = file.as_raw_fd();
        let mut ax_min = 0;
        let mut ax_max = 0;
        let mut ay_min = 0;
        let mut ay_max = 0;
        let mut ai = InputAbsInfo::default();
        unsafe {
            if libc::ioctl(fd, eviocgabs(ABS_MT_POSITION_X) as _, &mut ai) == 0 && ai.maximum > ai.minimum
            {
                ax_min = ai.minimum;
                ax_max = ai.maximum;
            } else if libc::ioctl(fd, eviocgabs(ABS_X) as _, &mut ai) == 0 && ai.maximum > ai.minimum {
                ax_min = ai.minimum;
                ax_max = ai.maximum;
            }
            if libc::ioctl(fd, eviocgabs(ABS_MT_POSITION_Y) as _, &mut ai) == 0 && ai.maximum > ai.minimum
            {
                ay_min = ai.minimum;
                ay_max = ai.maximum;
            } else if libc::ioctl(fd, eviocgabs(ABS_Y) as _, &mut ai) == 0 && ai.maximum > ai.minimum {
                ay_min = ai.minimum;
                ay_max = ai.maximum;
            }
        }
        Ok(Self {
            file,
            ax_min,
            ax_max,
            ay_min,
            ay_max,
            raw_x: 0,
            raw_y: 0,
            down: false,
            was_down: false,
            width,
            height,
        })
    }

    pub fn poll_tap(&mut self) -> Option<(i32, i32)> {
        let mut tap: Option<(i32, i32)> = None;
        let mut ev = InputEvent::default();
        let sz = std::mem::size_of::<InputEvent>();
        loop {
            let n = unsafe {
                libc::read(
                    self.file.as_raw_fd(),
                    &mut ev as *mut InputEvent as *mut libc::c_void,
                    sz,
                )
            };
            if n < sz as isize {
                break;
            }
            match ev.ev_type {
                EV_ABS => match ev.code {
                    ABS_X | ABS_MT_POSITION_X => self.raw_x = ev.value,
                    ABS_Y | ABS_MT_POSITION_Y => self.raw_y = ev.value,
                    ABS_MT_TRACKING_ID => self.down = ev.value >= 0,
                    _ => {}
                },
                EV_KEY if ev.code == BTN_TOUCH => {
                    self.down = ev.value != 0;
                }
                EV_SYN => {
                    if !self.down && self.was_down {
                        let px = scale_axis(self.raw_x, self.ax_min, self.ax_max, self.width);
                        let py = scale_axis(self.raw_y, self.ay_min, self.ay_max, self.height);
                        tap = Some((px, py));
                    }
                    self.was_down = self.down;
                }
                _ => {}
            }
        }
        tap
    }
}

#[cfg(target_os = "linux")]
pub fn try_unjam_rs485() -> bool {
    use std::fs::OpenOptions;
    use std::os::unix::io::AsRawFd;

    let Ok(file) = OpenOptions::new().read(true).write(true).open("/dev/ttyS5") else {
        return false;
    };
    let fd = file.as_raw_fd();
    // TIOCSTI injects a NUL byte to wake a wedged RS-485 UART without resetting Klipper MCUs.
    let byte: u8 = 0;
    let rc = unsafe { libc::ioctl(fd, libc::TIOCSTI as _, &byte as *const u8) };
    rc == 0
}

#[cfg(not(target_os = "linux"))]
pub fn try_unjam_rs485() -> bool {
    false
}

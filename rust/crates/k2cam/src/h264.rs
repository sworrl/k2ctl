pub const NAL_SLICE: u8 = 1;
pub const NAL_IDR: u8 = 5;
pub const NAL_SEI: u8 = 6;
pub const NAL_SPS: u8 = 7;
pub const NAL_PPS: u8 = 8;
pub const NAL_AUD: u8 = 9;

pub fn nal_type(nalu: &[u8]) -> Option<u8> {
    nalu.first().map(|b| b & 0x1f)
}

pub fn is_vcl(nalu: &[u8]) -> bool {
    matches!(nal_type(nalu), Some(1..=5))
}

pub fn split_annex_b(buf: &[u8]) -> Vec<Vec<u8>> {
    let mut out = Vec::new();
    let mut start: Option<usize> = None;
    let mut i = 0;
    while i + 2 < buf.len() {
        if buf[i] == 0 && buf[i + 1] == 0 && buf[i + 2] == 1 {
            if let Some(s) = start {
                push_trimmed(&mut out, &buf[s..i]);
            }
            i += 3;
            start = Some(i);
            continue;
        }
        i += 1;
    }
    match start {
        None => push_trimmed(&mut out, buf),
        Some(s) => push_trimmed(&mut out, &buf[s..]),
    }
    out
}

fn push_trimmed(out: &mut Vec<Vec<u8>>, slice: &[u8]) {
    let mut end = slice.len();
    while end > 0 && slice[end - 1] == 0 {
        end -= 1;
    }
    if end > 0 {
        out.push(slice[..end].to_vec());
    }
}

pub fn join_annex_b(nalus: &[Vec<u8>]) -> Vec<u8> {
    let cap: usize = nalus.iter().map(|n| 4 + n.len()).sum();
    let mut out = Vec::with_capacity(cap);
    for n in nalus {
        out.extend_from_slice(&[0, 0, 0, 1]);
        out.extend_from_slice(n);
    }
    out
}

pub fn has_idr(au: &[Vec<u8>]) -> bool {
    au.iter().any(|n| nal_type(n) == Some(NAL_IDR))
}

pub fn has_vcl(au: &[Vec<u8>]) -> bool {
    au.iter().any(|n| is_vcl(n))
}

pub fn param_sets(au: &[Vec<u8>]) -> (Option<Vec<u8>>, Option<Vec<u8>>) {
    let mut sps = None;
    let mut pps = None;
    for n in au {
        match nal_type(n) {
            Some(NAL_SPS) if sps.is_none() => sps = Some(n.clone()),
            Some(NAL_PPS) if pps.is_none() => pps = Some(n.clone()),
            _ => {}
        }
    }
    (sps, pps)
}

pub fn with_param_sets(
    au: Vec<Vec<u8>>,
    sps: Option<&[u8]>,
    pps: Option<&[u8]>,
) -> Vec<Vec<u8>> {
    let (hs, hp) = param_sets(&au);
    if (hs.is_some() && hp.is_some()) || sps.is_none() || pps.is_none() {
        return au;
    }
    let sps_u = sps.unwrap();
    let pps_u = pps.unwrap();
    let mut out = Vec::with_capacity(au.len() + 2);
    let mut inserted = false;
    for n in au {
        if !inserted && nal_type(&n) != Some(NAL_AUD) {
            if hs.is_none() {
                out.push(sps_u.to_vec());
            }
            if hp.is_none() {
                out.push(pps_u.to_vec());
            }
            inserted = true;
        }
        out.push(n);
    }
    out
}

fn first_mb_zero(nalu: &[u8]) -> bool {
    nalu.len() > 1 && (nalu[1] & 0x80) != 0
}

#[derive(Default)]
pub struct AuSplitter {
    cur: Vec<Vec<u8>>,
    has_vcl: bool,
}

impl AuSplitter {
    pub fn push(&mut self, nalu: Vec<u8>) -> Option<Vec<Vec<u8>>> {
        let t = nal_type(&nalu);
        let new_au = if self.has_vcl {
            match t {
                Some(NAL_AUD) | Some(NAL_SPS) | Some(NAL_PPS) | Some(NAL_SEI) => true,
                Some(1..=5) => first_mb_zero(&nalu),
                _ => false,
            }
        } else {
            false
        };
        let done = if new_au {
            self.has_vcl = false;
            Some(std::mem::take(&mut self.cur))
        } else {
            None
        };
        if is_vcl(&nalu) {
            self.has_vcl = true;
        }
        self.cur.push(nalu);
        done
    }

    pub fn flush(&mut self) -> Option<Vec<Vec<u8>>> {
        if self.cur.is_empty() {
            return None;
        }
        self.has_vcl = false;
        Some(std::mem::take(&mut self.cur))
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn split_and_join_annex_b_roundtrip() {
        let raw = vec![
            0, 0, 0, 1, 0x67, 0x42, 0x00, 0x1e, // SPS
            0, 0, 1, 0x68, 0xce, 0x38, 0x80,    // PPS
            0, 0, 0, 1, 0x65, 0x88, 0x84,       // IDR (first_mb=0 -> 0x88 bit7=1)
        ];
        let nalus = split_annex_b(&raw);
        assert_eq!(nalus.len(), 3);
        assert!(has_idr(&nalus));
        let (sps, pps) = param_sets(&nalus);
        assert!(sps.is_some());
        assert!(pps.is_some());
        let rejoined = join_annex_b(&nalus);
        assert_eq!(split_annex_b(&rejoined), nalus);
    }
}

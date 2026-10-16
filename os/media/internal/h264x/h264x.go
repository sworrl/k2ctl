// Package h264x holds the small amount of H.264 byte-stream handling k2cam needs:
// splitting Annex-B buffers into NAL units, grouping a raw stream into access units,
// and spotting keyframes and parameter sets. Spec: ITU-T H.264 Annex B and section 7.
package h264x

import "bytes"

// NAL unit types used here (H.264 table 7-1).
const (
	NALSlice = 1
	NALIDR   = 5
	NALSEI   = 6
	NALSPS   = 7
	NALPPS   = 8
	NALAUD   = 9
)

// Type returns the nal_unit_type of a NAL unit (without start code).
func Type(nalu []byte) int {
	if len(nalu) == 0 {
		return -1
	}
	return int(nalu[0] & 0x1f)
}

// IsVCL reports whether the NAL unit carries picture data.
func IsVCL(nalu []byte) bool {
	t := Type(nalu)
	return t >= 1 && t <= 5
}

// SplitAnnexB returns the NAL units in buf. Start codes may be 3 or 4 bytes.
// A buffer without any start code is returned as one NAL unit. Empty units are dropped.
// The returned slices point into buf.
func SplitAnnexB(buf []byte) [][]byte {
	var out [][]byte
	start := -1
	i := 0
	for i+2 < len(buf) {
		if buf[i] == 0 && buf[i+1] == 0 && buf[i+2] == 1 {
			if start >= 0 {
				out = appendNALU(out, buf[start:i])
			}
			i += 3
			start = i
			continue
		}
		i++
	}
	if start < 0 {
		return appendNALU(out, buf)
	}
	return appendNALU(out, buf[start:])
}

func appendNALU(out [][]byte, n []byte) [][]byte {
	// trailing zero bytes belong to the next start code (4-byte form) or are padding
	n = bytes.TrimRight(n, "\x00")
	if len(n) == 0 {
		return out
	}
	return append(out, n)
}

// JoinAnnexB writes NAL units as an Annex-B byte stream with 4-byte start codes.
func JoinAnnexB(nalus [][]byte) []byte {
	size := 0
	for _, n := range nalus {
		size += 4 + len(n)
	}
	out := make([]byte, 0, size)
	for _, n := range nalus {
		out = append(out, 0, 0, 0, 1)
		out = append(out, n...)
	}
	return out
}

// JoinAVCC writes NAL units with 4-byte big-endian length prefixes (MP4 sample format).
func JoinAVCC(nalus [][]byte) []byte {
	size := 0
	for _, n := range nalus {
		size += 4 + len(n)
	}
	out := make([]byte, 0, size)
	for _, n := range nalus {
		l := len(n)
		out = append(out, byte(l>>24), byte(l>>16), byte(l>>8), byte(l))
		out = append(out, n...)
	}
	return out
}

// HasIDR reports whether the access unit contains an IDR slice.
func HasIDR(au [][]byte) bool {
	for _, n := range au {
		if Type(n) == NALIDR {
			return true
		}
	}
	return false
}

// HasVCL reports whether the access unit contains any picture data.
func HasVCL(au [][]byte) bool {
	for _, n := range au {
		if IsVCL(n) {
			return true
		}
	}
	return false
}

// ParamSets returns the first SPS and PPS found in the access unit (nil if absent).
func ParamSets(au [][]byte) (sps, pps []byte) {
	for _, n := range au {
		switch Type(n) {
		case NALSPS:
			if sps == nil {
				sps = n
			}
		case NALPPS:
			if pps == nil {
				pps = n
			}
		}
	}
	return sps, pps
}

// WithParamSets returns au with sps and pps placed in front of the first VCL unit when the
// access unit has none of its own. AUD stays first. Used so every keyframe we hand out
// (RTSP, WebRTC, snapshot, timelapse) can be decoded on its own.
func WithParamSets(au [][]byte, sps, pps []byte) [][]byte {
	hs, hp := ParamSets(au)
	if (hs != nil && hp != nil) || sps == nil || pps == nil {
		return au
	}
	out := make([][]byte, 0, len(au)+2)
	inserted := false
	for _, n := range au {
		if !inserted && Type(n) != NALAUD {
			if hs == nil {
				out = append(out, sps)
			}
			if hp == nil {
				out = append(out, pps)
			}
			inserted = true
		}
		out = append(out, n)
	}
	return out
}

// Strip returns au without the given NAL unit types.
func Strip(au [][]byte, types ...int) [][]byte {
	out := make([][]byte, 0, len(au))
next:
	for _, n := range au {
		t := Type(n)
		for _, d := range types {
			if t == d {
				continue next
			}
		}
		out = append(out, n)
	}
	return out
}

// firstMBZero reports whether a slice NAL unit starts a new picture: first_mb_in_slice is
// ue(v) and equals 0 exactly when the first bit after the NAL header is 1.
func firstMBZero(nalu []byte) bool {
	return len(nalu) > 1 && nalu[1]&0x80 != 0
}

// AUSplitter groups a stream of NAL units into access units (H.264 7.4.1.2.3, simplified
// for streams without slice data partitioning or redundant pictures, which covers UVC
// cameras and x264 output).
type AUSplitter struct {
	cur    [][]byte
	hasVCL bool
}

// Push adds one NAL unit. It returns a completed access unit when nalu starts a new one.
func (s *AUSplitter) Push(nalu []byte) [][]byte {
	t := Type(nalu)
	newAU := false
	if s.hasVCL {
		switch {
		case t == NALAUD, t == NALSPS, t == NALPPS, t == NALSEI:
			newAU = true
		case t >= 1 && t <= 5 && firstMBZero(nalu):
			newAU = true
		}
	}
	var done [][]byte
	if newAU {
		done = s.cur
		s.cur = nil
		s.hasVCL = false
	}
	s.cur = append(s.cur, nalu)
	if IsVCL(nalu) {
		s.hasVCL = true
	}
	return done
}

// Flush returns the pending access unit, if it has picture data.
func (s *AUSplitter) Flush() [][]byte {
	cur := s.cur
	s.cur = nil
	if !s.hasVCL {
		return nil
	}
	s.hasVCL = false
	return cur
}

// SplitAUs splits a whole Annex-B stream into access units.
func SplitAUs(buf []byte) [][][]byte {
	var s AUSplitter
	var out [][][]byte
	for _, n := range SplitAnnexB(buf) {
		if au := s.Push(n); au != nil {
			out = append(out, au)
		}
	}
	if au := s.Flush(); au != nil {
		out = append(out, au)
	}
	return out
}

// ProfileLevelID returns the 6-hex-digit profile-level-id for SDP (RFC 6184) from an SPS,
// or "" if the SPS is too short.
func ProfileLevelID(sps []byte) string {
	if len(sps) < 4 {
		return ""
	}
	const hx = "0123456789abcdef"
	b := []byte{sps[1], sps[2], sps[3]}
	out := make([]byte, 0, 6)
	for _, c := range b {
		out = append(out, hx[c>>4], hx[c&0xf])
	}
	return string(out)
}

// Clone deep-copies an access unit so it no longer refers to a reused capture buffer.
func Clone(au [][]byte) [][]byte {
	size := 0
	for _, n := range au {
		size += len(n)
	}
	backing := make([]byte, 0, size)
	out := make([][]byte, len(au))
	for i, n := range au {
		start := len(backing)
		backing = append(backing, n...)
		out[i] = backing[start:len(backing):len(backing)]
	}
	return out
}

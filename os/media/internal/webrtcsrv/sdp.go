package webrtcsrv

import (
	"errors"
	"fmt"
	"strings"
)

// errNoH264 means the offer has no H.264 video the printer can send.
var errNoH264 = errors.New("offer has no H.264 video m-line")

// normalizeOffer makes standards-valid but sparse offers acceptable to the WebRTC stack,
// without touching what browsers send:
//   - line endings become CRLF,
//   - an H.264 payload type with no fmtp, or an fmtp missing packetization-mode or
//     profile-level-id, gets the RFC 6184 defaults spelled out (mode 0, baseline),
//   - a media section without a=mid gets its index as mid.
//
// It returns errNoH264 when no video section offers H.264 at all.
func normalizeOffer(sdp string) (string, error) {
	sdp = strings.ReplaceAll(sdp, "\r\n", "\n")
	lines := strings.Split(strings.TrimRight(sdp, "\n"), "\n")

	// split into the session part and media sections
	type section struct {
		lines []string
	}
	var sess []string
	var media []*section
	for _, l := range lines {
		l = strings.TrimRight(l, "\r ")
		if l == "" {
			continue
		}
		if strings.HasPrefix(l, "m=") {
			media = append(media, &section{lines: []string{l}})
			continue
		}
		if len(media) == 0 {
			sess = append(sess, l)
		} else {
			media[len(media)-1].lines = append(media[len(media)-1].lines, l)
		}
	}

	hasH264 := false
	for idx, m := range media {
		isVideo := strings.HasPrefix(m.lines[0], "m=video ")
		rtpmap := map[string]bool{}
		h264 := map[string]bool{}
		fmtpIdx := map[string]int{}
		hasMid := false
		for i, l := range m.lines {
			switch {
			case strings.HasPrefix(l, "a=mid:"):
				hasMid = true
			case strings.HasPrefix(l, "a=rtpmap:"):
				pt, enc := splitAttr(l[len("a=rtpmap:"):])
				rtpmap[pt] = true
				if strings.HasPrefix(strings.ToUpper(enc), "H264/") {
					h264[pt] = true
				}
			case strings.HasPrefix(l, "a=fmtp:"):
				pt, _ := splitAttr(l[len("a=fmtp:"):])
				fmtpIdx[pt] = i
			}
		}
		if len(rtpmap) > 0 {
			if fields := strings.Fields(m.lines[0]); len(fields) > 3 {
				kept := make([]string, 0, len(fields)-3)
				for _, pt := range fields[3:] {
					if rtpmap[pt] {
						kept = append(kept, pt)
					}
				}
				if len(kept) > 0 && len(kept) != len(fields)-3 {
					m.lines[0] = strings.Join(append(fields[:3], kept...), " ")
				}
			}
		}
		if isVideo && len(h264) > 0 && !strings.HasPrefix(m.lines[0], "m=video 0 ") {
			hasH264 = true
		}
		var out []string
		for _, l := range m.lines {
			if strings.HasPrefix(l, "a=fmtp:") {
				pt, params := splitAttr(l[len("a=fmtp:"):])
				if len(rtpmap) > 0 && !rtpmap[pt] {
					continue
				}
				if h264[pt] {
					l = "a=fmtp:" + pt + " " + fillH264Params(params)
				}
			} else if strings.HasPrefix(l, "a=rtcp-fb:") {
				pt, _ := splitAttr(l[len("a=rtcp-fb:"):])
				if len(rtpmap) > 0 && pt != "*" && !rtpmap[pt] {
					continue
				}
			}
			out = append(out, l)
			if strings.HasPrefix(l, "a=rtpmap:") {
				pt, _ := splitAttr(l[len("a=rtpmap:"):])
				if h264[pt] {
					if _, ok := fmtpIdx[pt]; !ok {
						out = append(out, "a=fmtp:"+pt+" "+fillH264Params(""))
					}
				}
			}
		}
		if !hasMid {
			out = append(out, fmt.Sprintf("a=mid:%d", idx))
		}
		m.lines = out
	}
	if !hasH264 {
		return "", errNoH264
	}
	var b strings.Builder
	for _, l := range sess {
		b.WriteString(l)
		b.WriteString("\r\n")
	}
	for _, m := range media {
		for _, l := range m.lines {
			b.WriteString(l)
			b.WriteString("\r\n")
		}
	}
	return b.String(), nil
}

func splitAttr(v string) (string, string) {
	i := strings.IndexByte(v, ' ')
	if i < 0 {
		return v, ""
	}
	return v[:i], strings.TrimSpace(v[i+1:])
}

func fillH264Params(params string) string {
	lp := strings.ToLower(params)
	add := []string{}
	if !strings.Contains(lp, "packetization-mode=") {
		add = append(add, "packetization-mode=0")
	}
	if !strings.Contains(lp, "profile-level-id=") {
		add = append(add, "profile-level-id=42001f")
	}
	if len(add) == 0 {
		return params
	}
	if strings.TrimSpace(params) == "" {
		return strings.Join(add, ";")
	}
	return strings.TrimRight(params, ";") + ";" + strings.Join(add, ";")
}

// rewriteMDNSCandidates replaces ".local" candidate addresses in an SDP with ip.
func rewriteMDNSCandidates(sdp, ip string) string {
	if ip == "" {
		return sdp
	}
	lines := strings.Split(sdp, "\n")
	for i, l := range lines {
		if !strings.HasPrefix(l, "a=candidate:") {
			continue
		}
		f := strings.Fields(l)
		if len(f) >= 6 && strings.HasSuffix(strings.ToLower(f[4]), ".local") {
			f[4] = ip
			lines[i] = strings.Join(f, " ")
			if strings.HasSuffix(l, "\r") {
				lines[i] += "\r"
			}
		}
	}
	return strings.Join(lines, "\n")
}

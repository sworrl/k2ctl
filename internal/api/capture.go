package api

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"net/http"
	"os"
	"strconv"
	"time"
)

// The printer's own AI writes the frame it is about to judge to this file: a 1280x720
// 24-bit BMP, refreshed every ~20 s while a print runs with AI detection on. Serving it
// as JPEG gives a still without WebRTC or a video decoder. Between prints it goes stale,
// so every reply says how old it is.
const aiCapturePath = "/mnt/UDISK/ai_image/main_capture.bmp"

// GET /api/camera/capture.jpg[?w=640]
func (s *Server) cameraCapture(w http.ResponseWriter, r *http.Request) {
	path := aiCapturePath
	if s.CapturePath != "" {
		path = s.CapturePath
	}
	img, mod, err := readCaptureBMP(path)
	if err != nil {
		fail(w, 404, err)
		return
	}
	if wq, _ := strconv.Atoi(r.URL.Query().Get("w")); wq >= 64 && wq < img.Bounds().Dx() {
		img = shrink(img, wq)
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 85}); err != nil {
		fail(w, 500, err)
		return
	}
	age := time.Since(mod)
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Last-Modified", mod.UTC().Format(http.TimeFormat))
	w.Header().Set("X-Capture-Age", strconv.Itoa(int(age.Seconds())))
	w.Header().Set("X-Capture-Source", "printer-ai")
	_, _ = w.Write(buf.Bytes())
}

// readCaptureBMP decodes an uncompressed 24-bit BMP (top-down or bottom-up). The file is
// rewritten in place, so a short read means we caught it mid-write: try again.
func readCaptureBMP(path string) (*image.RGBA, time.Time, error) {
	var lastErr error
	for try := 0; try < 3; try++ {
		if try > 0 {
			time.Sleep(150 * time.Millisecond)
		}
		st, err := os.Stat(path)
		if err != nil {
			return nil, time.Time{}, fmt.Errorf("no printer capture yet: %w", err)
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return nil, time.Time{}, err
		}
		img, err := decodeBMP24(b)
		if err != nil {
			lastErr = err
			continue
		}
		return img, st.ModTime(), nil
	}
	return nil, time.Time{}, lastErr
}

func decodeBMP24(b []byte) (*image.RGBA, error) {
	if len(b) < 54 || b[0] != 'B' || b[1] != 'M' {
		return nil, errors.New("capture: not a BMP")
	}
	off := int(binary.LittleEndian.Uint32(b[10:]))
	wd := int(int32(binary.LittleEndian.Uint32(b[18:])))
	ht := int(int32(binary.LittleEndian.Uint32(b[22:])))
	bpp := binary.LittleEndian.Uint16(b[28:])
	comp := binary.LittleEndian.Uint32(b[30:])
	if bpp != 24 || comp != 0 || wd <= 0 || wd > 8192 || ht == 0 {
		return nil, fmt.Errorf("capture: unsupported BMP (%dx%d, %d bpp, compression %d)", wd, ht, bpp, comp)
	}
	topDown := ht < 0
	if topDown {
		ht = -ht
	}
	stride := (wd*3 + 3) &^ 3
	if off+stride*ht > len(b) {
		return nil, errors.New("capture: BMP is short (being rewritten)")
	}
	img := image.NewRGBA(image.Rect(0, 0, wd, ht))
	for y := 0; y < ht; y++ {
		src := y
		if !topDown {
			src = ht - 1 - y
		}
		row := b[off+src*stride:]
		dst := img.Pix[y*img.Stride:]
		for x := 0; x < wd; x++ {
			dst[x*4], dst[x*4+1], dst[x*4+2], dst[x*4+3] = row[x*3+2], row[x*3+1], row[x*3], 0xff
		}
	}
	return img, nil
}

// shrink scales to width w with a box filter (good enough for a camera still).
func shrink(src *image.RGBA, w int) *image.RGBA {
	sw, sh := src.Bounds().Dx(), src.Bounds().Dy()
	h := sh * w / sw
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		y0, y1 := y*sh/h, (y+1)*sh/h
		for x := 0; x < w; x++ {
			x0, x1 := x*sw/w, (x+1)*sw/w
			var r, g, bl, n int
			for yy := y0; yy < y1; yy++ {
				p := src.Pix[yy*src.Stride+x0*4:]
				for xx := 0; xx < x1-x0; xx++ {
					r += int(p[xx*4])
					g += int(p[xx*4+1])
					bl += int(p[xx*4+2])
					n++
				}
			}
			if n == 0 {
				n = 1
			}
			o := dst.Pix[y*dst.Stride+x*4:]
			o[0], o[1], o[2], o[3] = uint8(r/n), uint8(g/n), uint8(bl/n), 0xff
		}
	}
	return dst
}

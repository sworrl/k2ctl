// Plain Objective-C (no C++), so it builds with the SDK's own headers only.
#import <AppKit/AppKit.h>
#import <CoreMedia/CoreMedia.h>
#import <CoreVideo/CoreVideo.h>
#import <VideoToolbox/VideoToolbox.h>
#include <stdlib.h>
#include <string.h>

void k2_mac_set_activation_regular(int regular) {
    NSApplicationActivationPolicy want = regular ? NSApplicationActivationPolicyRegular : NSApplicationActivationPolicyAccessory;
    if ([NSApp activationPolicy] != want) [NSApp setActivationPolicy:want];
    if (regular) [NSApp activateIgnoringOtherApps:YES];
}

// A sidebar material behind the window's left strip, under the Qt view (which paints that strip
// transparent). It follows the window's active state and light or dark by itself.
void k2_mac_sidebar_material(void *nsview, double width) {
    NSView *view = (__bridge NSView *)nsview;
    NSWindow *win = view.window;
    if (!win) return;
    NSView *content = win.contentView;
    NSView *frame = content.superview;
    if (!frame) return;
    NSVisualEffectView *fx = nil;
    for (NSView *v in frame.subviews)
        if ([v isKindOfClass:[NSVisualEffectView class]] && [v.identifier isEqualToString:@"k2Sidebar"]) fx = (NSVisualEffectView *)v;
    if (!fx) {
        fx = [[NSVisualEffectView alloc] initWithFrame:NSZeroRect];
        fx.identifier = @"k2Sidebar";
        fx.material = NSVisualEffectMaterialSidebar;
        fx.blendingMode = NSVisualEffectBlendingModeBehindWindow;
        fx.state = NSVisualEffectStateFollowsWindowActiveState;
        fx.autoresizingMask = NSViewHeightSizable | NSViewMaxXMargin;
        [frame addSubview:fx positioned:NSWindowBelow relativeTo:content];
    }
    NSRect r = content.frame;
    r.size.width = width;
    fx.frame = r;
}

// ---- VideoToolbox H.264 Annex-B decoder --------------------------------------------------------

typedef void (*k2_frame_cb)(void *user, const unsigned char *bgra, int w, int h, int stride);

typedef struct {
    k2_frame_cb cb;
    void *user;
    unsigned char *buf;
    size_t len, cap;
    unsigned char *sps;
    size_t sps_len;
    unsigned char *pps;
    size_t pps_len;
    int fmt_dirty;
    CMVideoFormatDescriptionRef fmt;
    VTDecompressionSessionRef sess;
} k2_h264_t;

static void k2_h264_on_frame(void *refCon, void *sourceFrameRefCon, OSStatus status,
                             VTDecodeInfoFlags infoFlags, CVImageBufferRef imageBuffer,
                             CMTime pts, CMTime dur) {
    (void)sourceFrameRefCon;
    (void)infoFlags;
    (void)pts;
    (void)dur;
    k2_h264_t *d = (k2_h264_t *)refCon;
    if (status != noErr || !imageBuffer || !d || !d->cb) return;
    if (CVPixelBufferLockBaseAddress(imageBuffer, kCVPixelBufferLock_ReadOnly) != kCVReturnSuccess) return;
    const unsigned char *base = (const unsigned char *)CVPixelBufferGetBaseAddress(imageBuffer);
    int w = (int)CVPixelBufferGetWidth(imageBuffer);
    int h = (int)CVPixelBufferGetHeight(imageBuffer);
    int stride = (int)CVPixelBufferGetBytesPerRow(imageBuffer);
    if (base && w > 0 && h > 0 && stride >= w * 4) {
        d->cb(d->user, base, w, h, stride);
    }
    CVPixelBufferUnlockBaseAddress(imageBuffer, kCVPixelBufferLock_ReadOnly);
}

static void k2_h264_free_session(k2_h264_t *d) {
    if (d->sess) {
        VTDecompressionSessionInvalidate(d->sess);
        CFRelease(d->sess);
        d->sess = NULL;
    }
    if (d->fmt) {
        CFRelease(d->fmt);
        d->fmt = NULL;
    }
}

static int k2_h264_ensure_session(k2_h264_t *d) {
    if (d->sess && !d->fmt_dirty) return 1;
    if (!d->sps || !d->pps) return 0;
    k2_h264_free_session(d);
    const uint8_t *ptrs[2] = { d->sps, d->pps };
    const size_t sizes[2] = { d->sps_len, d->pps_len };
    CMVideoFormatDescriptionRef fmt = NULL;
    OSStatus st = CMVideoFormatDescriptionCreateFromH264ParameterSets(kCFAllocatorDefault, 2, ptrs, sizes, 4, &fmt);
    if (st != noErr || !fmt) return 0;

    int32_t pixFmt = kCVPixelFormatType_32BGRA;
    CFNumberRef num = CFNumberCreate(kCFAllocatorDefault, kCFNumberSInt32Type, &pixFmt);
    const void *keys[1] = { kCVPixelBufferPixelFormatTypeKey };
    const void *vals[1] = { num };
    CFDictionaryRef attrs = CFDictionaryCreate(kCFAllocatorDefault, keys, vals, 1,
                                               &kCFTypeDictionaryKeyCallBacks, &kCFTypeDictionaryValueCallBacks);
    CFRelease(num);

    VTDecompressionOutputCallbackRecord cbRec;
    cbRec.decompressionOutputCallback = k2_h264_on_frame;
    cbRec.decompressionOutputRefCon = d;
    VTDecompressionSessionRef sess = NULL;
    st = VTDecompressionSessionCreate(kCFAllocatorDefault, fmt, NULL, attrs, &cbRec, &sess);
    CFRelease(attrs);
    if (st != noErr || !sess) {
        CFRelease(fmt);
        return 0;
    }
    d->fmt = fmt;
    d->sess = sess;
    d->fmt_dirty = 0;
    return 1;
}

static void k2_h264_handle_nal(k2_h264_t *d, const unsigned char *nal, size_t len) {
    while (len > 0 && nal[len - 1] == 0) len--;
    if (len == 0) return;
    unsigned char t = nal[0] & 0x1f;
    if (t == 7) {
        if (len != d->sps_len || !d->sps || memcmp(d->sps, nal, len) != 0) {
            free(d->sps);
            d->sps = (unsigned char *)malloc(len);
            if (d->sps) {
                memcpy(d->sps, nal, len);
                d->sps_len = len;
                d->fmt_dirty = 1;
            }
        }
        return;
    }
    if (t == 8) {
        if (len != d->pps_len || !d->pps || memcmp(d->pps, nal, len) != 0) {
            free(d->pps);
            d->pps = (unsigned char *)malloc(len);
            if (d->pps) {
                memcpy(d->pps, nal, len);
                d->pps_len = len;
                d->fmt_dirty = 1;
            }
        }
        return;
    }
    if (t != 1 && t != 5) return;
    if (!d->sess && t != 5) return; // start on an IDR keyframe
    if (!k2_h264_ensure_session(d)) return;

    size_t avcc_len = 4 + len;
    unsigned char *avcc = (unsigned char *)malloc(avcc_len);
    if (!avcc) return;
    avcc[0] = (unsigned char)((len >> 24) & 0xff);
    avcc[1] = (unsigned char)((len >> 16) & 0xff);
    avcc[2] = (unsigned char)((len >> 8) & 0xff);
    avcc[3] = (unsigned char)(len & 0xff);
    memcpy(avcc + 4, nal, len);

    CMBlockBufferRef block = NULL;
    OSStatus st = CMBlockBufferCreateWithMemoryBlock(kCFAllocatorDefault, avcc, avcc_len, kCFAllocatorDefault,
                                                     NULL, 0, avcc_len, 0, &block);
    if (st != noErr || !block) {
        free(avcc);
        return;
    }
    CMSampleBufferRef sample = NULL;
    const size_t sampleSize = avcc_len;
    st = CMSampleBufferCreateReady(kCFAllocatorDefault, block, d->fmt, 1, 0, NULL, 1, &sampleSize, &sample);
    CFRelease(block);
    if (st != noErr || !sample) return;

    VTDecompressionSessionDecodeFrame(d->sess, sample, 0, NULL, NULL);
    CFRelease(sample);
}

static ptrdiff_t find_start_code(const unsigned char *p, size_t n, size_t *sc_len) {
    if (n < 3) return -1;
    for (size_t i = 0; i + 3 <= n; ++i) {
        if (p[i] == 0 && p[i + 1] == 0) {
            if (p[i + 2] == 1) {
                *sc_len = 3;
                return (ptrdiff_t)i;
            }
            if (i + 4 <= n && p[i + 2] == 0 && p[i + 3] == 1) {
                *sc_len = 4;
                return (ptrdiff_t)i;
            }
        }
    }
    return -1;
}

void *k2_h264_create(k2_frame_cb cb, void *user) {
    k2_h264_t *d = (k2_h264_t *)calloc(1, sizeof(k2_h264_t));
    if (!d) return NULL;
    d->cb = cb;
    d->user = user;
    return d;
}

void k2_h264_reset(void *h) {
    k2_h264_t *d = (k2_h264_t *)h;
    if (!d) return;
    k2_h264_free_session(d);
    free(d->sps);
    d->sps = NULL;
    d->sps_len = 0;
    free(d->pps);
    d->pps = NULL;
    d->pps_len = 0;
    d->len = 0;
    d->fmt_dirty = 0;
}

void k2_h264_destroy(void *h) {
    k2_h264_t *d = (k2_h264_t *)h;
    if (!d) return;
    k2_h264_reset(d);
    free(d->buf);
    free(d);
}

void k2_h264_push(void *h, const unsigned char *data, size_t n) {
    k2_h264_t *d = (k2_h264_t *)h;
    if (!d || !data || n == 0) return;
    if (d->len + n > 4 * 1024 * 1024) {
        d->len = 0;
    }
    if (d->len + n > d->cap) {
        size_t ncap = d->cap ? d->cap * 2 : 131072;
        while (ncap < d->len + n) ncap *= 2;
        unsigned char *nb = (unsigned char *)realloc(d->buf, ncap);
        if (!nb) return;
        d->buf = nb;
        d->cap = ncap;
    }
    memcpy(d->buf + d->len, data, n);
    d->len += n;

    size_t sc1 = 0;
    ptrdiff_t p1 = find_start_code(d->buf, d->len, &sc1);
    if (p1 < 0) {
        if (d->len > 4) {
            memmove(d->buf, d->buf + d->len - 4, 4);
            d->len = 4;
        }
        return;
    }
    size_t pos = (size_t)p1;
    size_t sc_len = sc1;
    for (;;) {
        size_t nal_start = pos + sc_len;
        size_t sc2 = 0;
        ptrdiff_t rel = find_start_code(d->buf + nal_start, d->len - nal_start, &sc2);
        if (rel < 0) break;
        size_t next_pos = nal_start + (size_t)rel;
        k2_h264_handle_nal(d, d->buf + nal_start, next_pos - nal_start);
        pos = next_pos;
        sc_len = sc2;
    }
    if (pos > 0) {
        memmove(d->buf, d->buf + pos, d->len - pos);
        d->len -= pos;
    }
}


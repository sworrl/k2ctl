// HTTP and WebSocket clients. Only what Moonraker and k2ctl on 127.0.0.1 need: no TLS,
// no redirects, Connection: close on HTTP, unfragmented text frames out.
#include "net.h"
#include "app.h"
#include <errno.h>
#include <netdb.h>
#include <netinet/in.h>
#include <netinet/tcp.h>
#include <pthread.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <strings.h>
#include <sys/socket.h>
#include <sys/time.h>
#include <unistd.h>
#include <fcntl.h>

// ---- connection with a read buffer ----
typedef struct {
    int fd;
    char buf[16384];
    size_t pos, len;
} conn_t;

static int tcp_connect(const char *hostport, int timeout_s)
{
    char host[96], port[16] = "80";
    copy_str(host, sizeof host, hostport);
    char *c = strrchr(host, ':');
    if (c) { copy_str(port, sizeof port, c + 1); *c = 0; }
    struct addrinfo hints = {0}, *res = NULL;
    hints.ai_family = AF_UNSPEC;
    hints.ai_socktype = SOCK_STREAM;
    if (getaddrinfo(host, port, &hints, &res) != 0 || !res) return -1;
    int fd = -1;
    for (struct addrinfo *a = res; a; a = a->ai_next) {
        fd = socket(a->ai_family, a->ai_socktype, a->ai_protocol);
        if (fd < 0) continue;
        struct timeval tv = { timeout_s, 0 };
        setsockopt(fd, SOL_SOCKET, SO_RCVTIMEO, &tv, sizeof tv);
        setsockopt(fd, SOL_SOCKET, SO_SNDTIMEO, &tv, sizeof tv);
#ifdef SO_NOSIGPIPE
        int one = 1;
        setsockopt(fd, SOL_SOCKET, SO_NOSIGPIPE, &one, sizeof one);
#endif
        if (connect(fd, a->ai_addr, a->ai_addrlen) == 0) break;
        close(fd);
        fd = -1;
    }
    freeaddrinfo(res);
    if (fd >= 0) {
        int one = 1;
        setsockopt(fd, IPPROTO_TCP, TCP_NODELAY, &one, sizeof one);
    }
    return fd;
}

#ifndef MSG_NOSIGNAL
#define MSG_NOSIGNAL 0
#endif

static int send_all(int fd, const void *p, size_t n)
{
    const char *c = p;
    while (n) {
        ssize_t k = send(fd, c, n, MSG_NOSIGNAL);
        if (k < 0 && errno == EINTR) continue;
        if (k <= 0) return -1;
        c += k;
        n -= (size_t)k;
    }
    return 0;
}

static int fill(conn_t *c)
{
    if (c->pos < c->len) return 1;
    for (;;) {
        ssize_t k = recv(c->fd, c->buf, sizeof c->buf, 0);
        if (k < 0 && errno == EINTR) continue;
        if (k <= 0) return 0;
        c->pos = 0;
        c->len = (size_t)k;
        return 1;
    }
}

static int read_exact(conn_t *c, void *dst, size_t n)
{
    char *d = dst;
    while (n) {
        if (!fill(c)) return -1;
        size_t k = c->len - c->pos;
        if (k > n) k = n;
        memcpy(d, c->buf + c->pos, k);
        c->pos += k;
        d += k;
        n -= k;
    }
    return 0;
}

// Reads one CRLF line without the line end. Returns its length or -1.
static int read_line(conn_t *c, char *out, size_t n)
{
    size_t l = 0;
    for (;;) {
        if (!fill(c)) return -1;
        char ch = c->buf[c->pos++];
        if (ch == '\n') break;
        if (ch != '\r' && l + 1 < n) out[l++] = ch;
    }
    out[l] = 0;
    return (int)l;
}

void url_path_escape(char *out, size_t n, const char *in)
{
    static const char hex[] = "0123456789ABCDEF";
    size_t o = 0;
    for (; *in && o + 4 < n; in++) {
        unsigned char ch = (unsigned char)*in;
        if ((ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9') ||
            ch == '-' || ch == '_' || ch == '.' || ch == '~' || ch == '/') {
            out[o++] = (char)ch;
        } else {
            out[o++] = '%';
            out[o++] = hex[ch >> 4];
            out[o++] = hex[ch & 15];
        }
    }
    out[o] = 0;
}

// ---- HTTP ----
typedef struct {
    int status;
    long clen;        // -1 when absent
    long total;
    int chunked;
} hdr_t;

static int read_headers(conn_t *c, hdr_t *h)
{
    char line[1024];
    h->status = -1; h->clen = -1; h->total = -1; h->chunked = 0;
    if (read_line(c, line, sizeof line) < 0) return -1;
    if (strncmp(line, "HTTP/1.", 7) != 0) return -1;
    h->status = atoi(line + 9);
    for (;;) {
        int l = read_line(c, line, sizeof line);
        if (l < 0) return -1;
        if (l == 0) break;
        if (!strncasecmp(line, "Content-Length:", 15)) h->clen = atol(line + 15);
        else if (!strncasecmp(line, "Transfer-Encoding:", 18) && strstr(line, "chunked")) h->chunked = 1;
        else if (!strncasecmp(line, "Content-Range:", 14)) {
            char *sl = strchr(line, '/');
            if (sl && sl[1] != '*') h->total = atol(sl + 1);
        }
    }
    if (h->total < 0) h->total = h->clen;
    return 0;
}

// Body reader shared by request and stream: calls sink with each piece.
static int read_body(conn_t *c, hdr_t *h, int (*sink)(void *, const char *, size_t), void *u)
{
    if (h->chunked) {
        char line[64];
        for (;;) {
            if (read_line(c, line, sizeof line) < 0) return -1;
            long n = strtol(line, NULL, 16);
            if (n <= 0) break;
            while (n > 0) {
                if (!fill(c)) return -1;
                size_t k = c->len - c->pos;
                if ((long)k > n) k = (size_t)n;
                if (sink(u, c->buf + c->pos, k)) return 0;
                c->pos += k;
                n -= (long)k;
            }
            if (read_line(c, line, sizeof line) < 0) return -1;
        }
        return 0;
    }
    long left = h->clen;
    while (left != 0) {
        if (!fill(c)) return left < 0 ? 0 : -1;   // no length: EOF ends the body
        size_t k = c->len - c->pos;
        if (left > 0 && (long)k > left) k = (size_t)left;
        if (sink(u, c->buf + c->pos, k)) return 0;
        c->pos += k;
        if (left > 0) left -= (long)k;
    }
    return 0;
}

typedef struct { char *p; size_t len, cap, max; } growbuf_t;

static int grow_sink(void *u, const char *b, size_t n)
{
    growbuf_t *g = u;
    if (g->len + n > g->max) n = g->max - g->len;
    if (g->len + n + 1 > g->cap) {
        size_t nc = g->cap ? g->cap * 2 : 65536;
        while (nc < g->len + n + 1) nc *= 2;
        char *np = realloc(g->p, nc);
        if (!np) return 1;
        g->p = np;
        g->cap = nc;
    }
    memcpy(g->p + g->len, b, n);
    g->len += n;
    g->p[g->len] = 0;
    return g->len >= g->max;
}

static int open_request(conn_t *c, const char *hostport, const char *method, const char *path,
                        const char *ctype, const void *body, size_t blen, const char *range)
{
    c->fd = tcp_connect(hostport, 15);
    c->pos = c->len = 0;
    if (c->fd < 0) return -1;
    char head[2048];
    int hl = snprintf(head, sizeof head,
                      "%s %s HTTP/1.1\r\nHost: %s\r\nUser-Agent: k2screen/" K2SCREEN_VERSION "\r\n"
                      "Accept-Encoding: identity\r\nConnection: close\r\n",
                      method, path, hostport);
    if (range && hl < (int)sizeof head) hl += snprintf(head + hl, sizeof head - hl, "Range: %s\r\n", range);
    if (body && hl < (int)sizeof head)
        hl += snprintf(head + hl, sizeof head - hl, "Content-Type: %s\r\nContent-Length: %zu\r\n",
                       ctype ? ctype : "application/json", blen);
    if (hl < (int)sizeof head) hl += snprintf(head + hl, sizeof head - hl, "\r\n");
    if (hl >= (int)sizeof head || send_all(c->fd, head, (size_t)hl) || (body && blen && send_all(c->fd, body, blen))) {
        close(c->fd);
        c->fd = -1;
        return -1;
    }
    return 0;
}

int http_request(const char *hostport, const char *method, const char *path,
                 const char *ctype, const void *body, size_t blen,
                 const char *range, size_t max_body, http_resp_t *out)
{
    memset(out, 0, sizeof *out);
    out->status = -1;
    out->total = -1;
    conn_t *c = malloc(sizeof *c);
    if (!c) return -1;
    if (open_request(c, hostport, method, path, ctype, body, blen, range)) { free(c); return -1; }
    hdr_t h;
    if (read_headers(c, &h) == 0) {
        growbuf_t g = { NULL, 0, 0, max_body ? max_body : (size_t)64 << 20 };
        if (read_body(c, &h, grow_sink, &g) == 0) {
            out->status = h.status;
            out->total = h.total;
        }
        if (!g.p) g.p = calloc(1, 1);
        out->body = g.p;
        out->len = g.len;
    }
    close(c->fd);
    free(c);
    return out->status;
}

void http_free(http_resp_t *r)
{
    free(r->body);
    r->body = NULL;
}

int http_stream(const char *hostport, const char *path,
                int (*sink)(void *u, const char *buf, size_t n), void *u, long *total)
{
    conn_t *c = malloc(sizeof *c);
    if (!c) return -1;
    if (total) *total = -1;
    if (open_request(c, hostport, "GET", path, NULL, NULL, 0, NULL)) { free(c); return -1; }
    hdr_t h;
    int rc = -1;
    if (read_headers(c, &h) == 0) {
        if (total) *total = h.total;
        if (h.status / 100 != 2 || read_body(c, &h, sink, u) == 0) rc = h.status;
    }
    close(c->fd);
    free(c);
    return rc;
}

// ---- WebSocket ----
struct ws {
    conn_t c;
    pthread_mutex_t wmu;
    char *msg;
    size_t mlen, mcap;
};

static void rand_bytes(uint8_t *p, size_t n)
{
    static int seeded;
    int fd = open("/dev/urandom", O_RDONLY);
    if (fd >= 0) {
        ssize_t k = read(fd, p, n);
        close(fd);
        if (k == (ssize_t)n) return;
    }
    if (!seeded) { srand((unsigned)now_ms()); seeded = 1; }
    for (size_t i = 0; i < n; i++) p[i] = (uint8_t)rand();
}

static void b64(const uint8_t *in, size_t n, char *out)
{
    static const char t[] = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/";
    size_t o = 0;
    for (size_t i = 0; i < n; i += 3) {
        uint32_t v = (uint32_t)in[i] << 16 | (i + 1 < n ? (uint32_t)in[i + 1] << 8 : 0) | (i + 2 < n ? in[i + 2] : 0);
        out[o++] = t[v >> 18 & 63];
        out[o++] = t[v >> 12 & 63];
        out[o++] = i + 1 < n ? t[v >> 6 & 63] : '=';
        out[o++] = i + 2 < n ? t[v & 63] : '=';
    }
    out[o] = 0;
}

ws_t *ws_connect(const char *hostport, const char *path)
{
    ws_t *w = calloc(1, sizeof *w);
    if (!w) return NULL;
    w->c.fd = tcp_connect(hostport, 5);
    if (w->c.fd < 0) { free(w); return NULL; }
    uint8_t key[16];
    char k64[32];
    rand_bytes(key, sizeof key);
    b64(key, sizeof key, k64);
    char req[512];
    int n = snprintf(req, sizeof req,
                     "GET %s HTTP/1.1\r\nHost: %s\r\nUpgrade: websocket\r\nConnection: Upgrade\r\n"
                     "Sec-WebSocket-Key: %s\r\nSec-WebSocket-Version: 13\r\n"
                     "User-Agent: k2screen/" K2SCREEN_VERSION "\r\n\r\n",
                     path, hostport, k64);
    hdr_t h;
    if (send_all(w->c.fd, req, (size_t)n) || read_headers(&w->c, &h) || h.status != 101) {
        close(w->c.fd);
        free(w);
        return NULL;
    }
    // Moonraker pushes status updates at a steady pace; a long silence means a dead link.
    struct timeval tv = { 30, 0 };
    setsockopt(w->c.fd, SOL_SOCKET, SO_RCVTIMEO, &tv, sizeof tv);
    pthread_mutex_init(&w->wmu, NULL);
    return w;
}

static int ws_send_frame(ws_t *w, int op, const void *data, size_t n)
{
    uint8_t hdr[14];
    size_t hl = 0;
    hdr[hl++] = (uint8_t)(0x80 | op);
    if (n < 126) hdr[hl++] = (uint8_t)(0x80 | n);
    else if (n < 65536) { hdr[hl++] = 0x80 | 126; hdr[hl++] = (uint8_t)(n >> 8); hdr[hl++] = (uint8_t)n; }
    else {
        hdr[hl++] = 0x80 | 127;
        for (int i = 7; i >= 0; i--) hdr[hl++] = (uint8_t)((uint64_t)n >> (8 * i));
    }
    uint8_t mask[4];
    rand_bytes(mask, 4);
    memcpy(hdr + hl, mask, 4);
    hl += 4;
    uint8_t *buf = malloc(hl + n);
    if (!buf) return -1;
    memcpy(buf, hdr, hl);
    const uint8_t *d = data;
    for (size_t i = 0; i < n; i++) buf[hl + i] = d[i] ^ mask[i & 3];
    pthread_mutex_lock(&w->wmu);
    int rc = send_all(w->c.fd, buf, hl + n);
    pthread_mutex_unlock(&w->wmu);
    free(buf);
    return rc;
}

int ws_send_text(ws_t *w, const char *s, size_t n) { return ws_send_frame(w, 1, s, n); }

int ws_recv(ws_t *w, char **msg, size_t *len)
{
    w->mlen = 0;
    for (;;) {
        uint8_t h[2];
        if (read_exact(&w->c, h, 2)) return -1;
        int fin = h[0] & 0x80, op = h[0] & 0x0f;
        uint64_t n = h[1] & 0x7f;
        if (n == 126) {
            uint8_t e[2];
            if (read_exact(&w->c, e, 2)) return -1;
            n = (uint64_t)e[0] << 8 | e[1];
        } else if (n == 127) {
            uint8_t e[8];
            if (read_exact(&w->c, e, 8)) return -1;
            n = 0;
            for (int i = 0; i < 8; i++) n = n << 8 | e[i];
        }
        uint8_t mask[4] = {0};
        int masked = h[1] & 0x80;
        if (masked && read_exact(&w->c, mask, 4)) return -1;
        if (n > (64u << 20)) return -1;
        if (op >= 8) {                        // control frame
            uint8_t ctl[125];
            if (n > sizeof ctl || read_exact(&w->c, ctl, (size_t)n)) return -1;
            if (op == 8) return -1;           // close
            if (op == 9) ws_send_frame(w, 10, ctl, (size_t)n);  // ping -> pong
            continue;
        }
        if (w->mlen + n + 1 > w->mcap) {
            size_t nc = w->mcap ? w->mcap : 65536;
            while (nc < w->mlen + n + 1) nc *= 2;
            char *np = realloc(w->msg, nc);
            if (!np) return -1;
            w->msg = np;
            w->mcap = nc;
        }
        if (read_exact(&w->c, w->msg + w->mlen, (size_t)n)) return -1;
        if (masked)
            for (uint64_t i = 0; i < n; i++) w->msg[w->mlen + i] ^= mask[i & 3];
        w->mlen += (size_t)n;
        if (fin) {
            w->msg[w->mlen] = 0;
            *msg = w->msg;
            *len = w->mlen;
            return 0;
        }
    }
}

void ws_close(ws_t *w)
{
    if (!w) return;
    ws_send_frame(w, 8, "\x03\xe8", 2);
    shutdown(w->c.fd, SHUT_RDWR);
    close(w->c.fd);
    free(w->msg);
    pthread_mutex_destroy(&w->wmu);
    free(w);
}

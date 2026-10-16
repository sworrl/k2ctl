// Minimal HTTP/1.1 and WebSocket (RFC 6455) clients for localhost services.
// Blocking; call them from worker threads, never from the UI thread.
#ifndef K2_NET_H
#define K2_NET_H

#include <stddef.h>
#include <stdint.h>

typedef struct {
    int status;              // HTTP status, or -1 on a connection error
    char *body;              // NUL-terminated, malloc'd
    size_t len;
    long total;              // full size from Content-Range or Content-Length, -1 unknown
} http_resp_t;

// body may be NULL. ctype is the Content-Type of the body. max_body caps what is kept.
int http_request(const char *hostport, const char *method, const char *path,
                 const char *ctype, const void *body, size_t blen,
                 const char *range, size_t max_body, http_resp_t *out);
void http_free(http_resp_t *r);

// Streams the body to sink in chunks. sink returns nonzero to stop early.
// total gets the Content-Length (or -1). Returns the HTTP status or -1.
int http_stream(const char *hostport, const char *path,
                int (*sink)(void *u, const char *buf, size_t n), void *u, long *total);

// Percent-encodes everything but unreserved characters and '/'.
void url_path_escape(char *out, size_t n, const char *in);

typedef struct ws ws_t;
ws_t *ws_connect(const char *hostport, const char *path);
int ws_send_text(ws_t *w, const char *s, size_t n);     // thread-safe against itself
int ws_recv(ws_t *w, char **msg, size_t *len);           // 0 = got a text message
void ws_close(ws_t *w);

#endif

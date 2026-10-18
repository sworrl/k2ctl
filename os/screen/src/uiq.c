// Printer state lock, the UI-thread queue and a small worker pool.
#include "app.h"
#include <pthread.h>
#include <stdlib.h>
#include <string.h>
#ifdef __linux__
#include <sys/resource.h>
#include <sys/syscall.h>
#include <unistd.h>
#endif

// ---- printer state ----
static printer_t st;
static pthread_mutex_t st_mu = PTHREAD_MUTEX_INITIALIZER;

void state_init(void)
{
    memset(&st, 0, sizeof st);
    copy_str(st.klippy, sizeof st.klippy, "disconnected");
    copy_str(st.pstate, sizeof st.pstate, "standby");
    st.speed_factor = st.extrude_factor = 1;
    st.fan_part = st.fan_aux = st.fan_chamber = -1;
    st.cfs_enable = st.box_filament = -1;
    st.rack_color = 0x5d7188;
}

void state_get(printer_t *out)
{
    pthread_mutex_lock(&st_mu);
    *out = st;
    pthread_mutex_unlock(&st_mu);
}

printer_t *state_lock(void)
{
    pthread_mutex_lock(&st_mu);
    return &st;
}

void state_unlock(void) { pthread_mutex_unlock(&st_mu); }

// ---- queue: a singly linked FIFO behind a mutex ----
typedef struct item { task_fn fn; void *arg; struct item *next; } item_t;
typedef struct { item_t *head, *tail; pthread_mutex_t mu; pthread_cond_t cv; } fifo_t;

static void fifo_init(fifo_t *q)
{
    q->head = q->tail = NULL;
    pthread_mutex_init(&q->mu, NULL);
    pthread_cond_init(&q->cv, NULL);
}

static void fifo_push(fifo_t *q, task_fn fn, void *arg)
{
    item_t *it = malloc(sizeof *it);
    if (!it) return;
    it->fn = fn; it->arg = arg; it->next = NULL;
    pthread_mutex_lock(&q->mu);
    if (q->tail) q->tail->next = it; else q->head = it;
    q->tail = it;
    pthread_cond_signal(&q->cv);
    pthread_mutex_unlock(&q->mu);
}

static item_t *fifo_take_all(fifo_t *q)
{
    pthread_mutex_lock(&q->mu);
    item_t *h = q->head;
    q->head = q->tail = NULL;
    pthread_mutex_unlock(&q->mu);
    return h;
}

static item_t *fifo_wait_one(fifo_t *q)
{
    pthread_mutex_lock(&q->mu);
    while (!q->head) pthread_cond_wait(&q->cv, &q->mu);
    item_t *it = q->head;
    q->head = it->next;
    if (!q->head) q->tail = NULL;
    pthread_mutex_unlock(&q->mu);
    return it;
}

static fifo_t uiq, workq;

void uiq_init(void) { fifo_init(&uiq); }
void uiq_post(task_fn fn, void *arg) { fifo_push(&uiq, fn, arg); }

void uiq_drain(void)
{
    item_t *it = fifo_take_all(&uiq);
    while (it) {
        item_t *n = it->next;
        it->fn(it->arg);
        free(it);
        it = n;
    }
}

static void *worker(void *u)
{
    (void)u;
#ifdef __linux__
    // gcode parsing and full redraws are heavy: keep them well below Klipper and the UI
    setpriority(PRIO_PROCESS, (id_t)syscall(SYS_gettid), 10);
#endif
    for (;;) {
        item_t *it = fifo_wait_one(&workq);
        it->fn(it->arg);
        free(it);
    }
    return NULL;
}

void work_init(int threads)
{
    fifo_init(&workq);
    for (int i = 0; i < threads; i++) {
        pthread_t t;
        pthread_attr_t a;
        pthread_attr_init(&a);
        pthread_attr_setstacksize(&a, 256 * 1024);
        pthread_attr_setdetachstate(&a, PTHREAD_CREATE_DETACHED);
        pthread_create(&t, &a, worker, NULL);
        pthread_attr_destroy(&a);
    }
}

void work_submit(task_fn fn, void *arg) { fifo_push(&workq, fn, arg); }

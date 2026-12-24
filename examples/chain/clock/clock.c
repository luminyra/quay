// Shifts the wall clock of one process by CLOCK_OFFSET seconds, for the runs
// that cross midnight; the machine keeps its time.
#include <stdlib.h>
#include <time.h>
#include <sys/time.h>
#define INTERPOSE(r, o) __attribute__((used)) static struct { const void *a, *b; } _i_##o __attribute__((section("__DATA,__interpose"))) = {(const void *)(unsigned long)&r, (const void *)(unsigned long)&o}
static long offset(void) { static long v = -1; if (v == -1) { const char *s = getenv("CLOCK_OFFSET"); v = s ? atol(s) : 0; } return v; }
static int gettime(clockid_t id, struct timespec *ts) { int r = clock_gettime(id, ts); if (r == 0 && id == CLOCK_REALTIME) ts->tv_sec += offset(); return r; }
INTERPOSE(gettime, clock_gettime);

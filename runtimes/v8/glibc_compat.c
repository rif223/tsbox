/* V8 built from source against the build host's glibc 2.39 headers references the C23 aliases
 * __isoc23_strto* / __isoc23_sscanf (GLIBC_2.38). The tsbox rootfs is Debian with glibc 2.36: defining the
 * aliases in the executable resolves them at link time, so no GLIBC_2.38 symbol is imported. Compiled as C11
 * without _GNU_SOURCE, so the calls below are the classic (pre-C23) functions. The only C23 difference
 * (0b prefixes) does not matter for V8's uses (flag and /proc parsing). */
#include <stdarg.h>
#include <stdio.h>
#include <stdlib.h>
long __isoc23_strtol(const char *s, char **e, int b) { return strtol(s, e, b); }
unsigned long __isoc23_strtoul(const char *s, char **e, int b) { return strtoul(s, e, b); }
long long __isoc23_strtoll(const char *s, char **e, int b) { return strtoll(s, e, b); }
unsigned long long __isoc23_strtoull(const char *s, char **e, int b) { return strtoull(s, e, b); }
int __isoc23_sscanf(const char *s, const char *f, ...) {
  va_list a;
  va_start(a, f);
  int r = vsscanf(s, f, a);
  va_end(a);
  return r;
}

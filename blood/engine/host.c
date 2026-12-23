// What Blood's library does not say about this machine.
#include <stdint.h>
#include <string.h>
#include <sys/stat.h>
#include <unistd.h>
#ifdef __APPLE__
#include <mach-o/dyld.h>
#endif

// Whether the user aqt-rig runs as owns path.
int32_t rig_owns(const char *path, size_t len) {
  char name[4096];
  struct stat info;
  if (len >= sizeof name) return 0;
  memcpy(name, path, len);
  name[len] = 0;
  return stat(name, &info) == 0 && info.st_uid == geteuid();
}

uint32_t rig_user_id(void) { return getuid(); }

// Writes the path of the running program, and returns its length, or 0 when nothing says it.
size_t rig_program(char *out, size_t cap) {
#ifdef __APPLE__
  uint32_t size = (uint32_t)cap;
  return _NSGetExecutablePath(out, &size) == 0 ? strlen(out) : 0;
#else
  ssize_t len = readlink("/proc/self/exe", out, cap);
  return len > 0 && (size_t)len < cap ? (size_t)len : 0;
#endif
}

// Writes the name of this machine, and returns its length, or 0 when it has none.
size_t rig_host_name(char *out, size_t cap) {
  if (gethostname(out, cap) != 0) return 0;
  out[cap - 1] = 0;
  return strlen(out);
}

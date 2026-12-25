// What Blood's library does not say about this machine or cannot do on it.
#include <stdint.h>
#include <string.h>

#ifdef _WIN32
#define WIN32_LEAN_AND_MEAN
#include <windows.h>
#include <aclapi.h>
#include <stdlib.h>
#include <winioctl.h>

// A text of Blood as Windows takes it, for the caller to free, or NULL.
static wchar_t *wide(const char *text, size_t len) {
  int units = len ? MultiByteToWideChar(CP_UTF8, MB_ERR_INVALID_CHARS, text, (int)len, NULL, 0) : 0;
  wchar_t *out = calloc((size_t)units + 1, sizeof *out);
  if (out && units) MultiByteToWideChar(CP_UTF8, 0, text, (int)len, out, units);
  if (out && len && !units) free(out), out = NULL;
  return out;
}

// The same for the path of a file. One of 260 units or more needs a prefix that lets it be long.
static wchar_t *wide_path(const char *text, size_t len) {
  int share = len > 2 && text[0] == '\\' && text[1] == '\\', drive = len > 2 && text[1] == ':' && text[2] == '\\';
  wchar_t *plain = wide(text, len);
  if (!plain || wcslen(plain) < 248 || !(drive || share) || (share && text[2] == '?')) return plain;
  const wchar_t *start = share ? L"\\\\?\\UNC\\" : L"\\\\?\\", *rest = share ? plain + 2 : plain;
  wchar_t *out = calloc(wcslen(start) + wcslen(rest) + 1, sizeof *out);
  if (out) wcscpy(out, start), wcscat(out, rest);
  free(plain);
  return out;
}

// Whether the user owns path, as git's safe.directory check asks it: the owner is the user, or the
// Administrators group while the user is one of them, which owns what an elevated process makes.
int32_t rig_owns(const char *path, size_t len) {
  wchar_t *name = wide_path(path, len);
  PSID owner = NULL;
  PSECURITY_DESCRIPTOR security = NULL;
  HANDLE token = NULL;
  _Alignas(8) BYTE user[sizeof(TOKEN_USER) + SECURITY_MAX_SID_SIZE], admins[SECURITY_MAX_SID_SIZE];
  DWORD size = sizeof admins;
  BOOL owns = FALSE;
  if (name && GetNamedSecurityInfoW(name, SE_FILE_OBJECT, OWNER_SECURITY_INFORMATION, &owner, NULL, NULL, NULL, &security) == ERROR_SUCCESS &&
      OpenProcessToken(GetCurrentProcess(), TOKEN_QUERY, &token)) {
    DWORD got;
    owns = GetTokenInformation(token, TokenUser, user, sizeof user, &got) && EqualSid(owner, ((TOKEN_USER *)user)->User.Sid);
    if (!owns && CreateWellKnownSid(WinBuiltinAdministratorsSid, NULL, admins, &size) && EqualSid(owner, admins) &&
        !CheckTokenMembership(NULL, admins, &owns))
      owns = FALSE;
  }
  if (token) CloseHandle(token);
  LocalFree(security);
  free(name);
  return owns != 0;
}

uint32_t rig_user_id(void) { return 0; }

// Writes the path of the running program, and returns its length, or 0 when nothing says it.
size_t rig_program(char *out, size_t cap) {
  DWORD room = 32768;
  wchar_t *name = calloc(room, sizeof *name);
  DWORD units = name ? GetModuleFileNameW(NULL, name, room) : 0;
  int len = units && units < room ? WideCharToMultiByte(CP_UTF8, 0, name, (int)units, out, (int)cap, NULL, NULL) : 0;
  free(name);
  return (size_t)len;
}

// Writes the name of this machine, and returns its length, or 0 when it has none.
size_t rig_host_name(char *out, size_t cap) {
  wchar_t name[256];
  DWORD units = 256;
  if (!GetComputerNameExW(ComputerNamePhysicalDnsHostname, name, &units)) return 0;
  return (size_t)WideCharToMultiByte(CP_UTF8, 0, name, (int)units, out, (int)cap, NULL, NULL);
}

// Whether a person could type into the console. The one that `conhost.exe --headless` gives a
// scheduled task has no window, although it looks like a terminal.
int32_t rig_has_window(void) { return GetConsoleWindow() != NULL; }

// Whether path is on a mapped network drive.
int32_t rig_on_network(const char *path, size_t len) {
  if (len < 2 || path[1] != ':') return 0;
  wchar_t root[] = {(wchar_t)path[0], L':', L'\\', 0};
  return GetDriveTypeW(root) == DRIVE_REMOTE;
}

// Makes a symbolic link to a file and returns 0 or the error of Windows. An account may make one
// when Developer Mode is on.
uint32_t rig_link_file(const char *path, size_t len, const char *target, size_t target_len) {
  wchar_t *from = wide_path(path, len), *to = wide(target, target_len);
  DWORD error = !from || !to ? ERROR_INVALID_NAME
    : CreateSymbolicLinkW(from, to, SYMBOLIC_LINK_FLAG_ALLOW_UNPRIVILEGED_CREATE) ? 0 : GetLastError();
  free(from);
  free(to);
  return error;
}

// Turns the empty folder at path into a junction to target, an absolute path, and returns 0 or the
// error of Windows. Every account may make a junction, unlike a symbolic link.
uint32_t rig_link_folder(const char *path, size_t len, const char *target, size_t target_len) {
  struct {
    DWORD tag;
    WORD size, reserved, name_at, name_size, shown_at, shown_size;
    wchar_t text[(MAXIMUM_REPARSE_DATA_BUFFER_SIZE - 16) / sizeof(wchar_t)];
  } *data = calloc(1, sizeof *data);
  wchar_t *at = wide_path(path, len), *to = wide(target, target_len);
  DWORD error = ERROR_INVALID_NAME, got;
  size_t shown = to ? wcslen(to) : 0, name = shown + 4;
  if (data && at && shown && name + shown + 2 <= sizeof data->text / sizeof *data->text) {
    memcpy(data->text, L"\\??\\", 4 * sizeof(wchar_t));
    memcpy(data->text + 4, to, shown * sizeof(wchar_t));
    memcpy(data->text + name + 1, to, shown * sizeof(wchar_t));
    data->tag = IO_REPARSE_TAG_MOUNT_POINT;
    data->name_size = (WORD)(name * sizeof(wchar_t));
    data->shown_at = (WORD)((name + 1) * sizeof(wchar_t));
    data->shown_size = (WORD)(shown * sizeof(wchar_t));
    data->size = (WORD)(8 + (name + shown + 2) * sizeof(wchar_t));
    HANDLE folder = CreateFileW(at, GENERIC_WRITE, 0, NULL, OPEN_EXISTING, FILE_FLAG_OPEN_REPARSE_POINT | FILE_FLAG_BACKUP_SEMANTICS, NULL);
    error = folder != INVALID_HANDLE_VALUE && DeviceIoControl(folder, FSCTL_SET_REPARSE_POINT, data, 8 + data->size, NULL, 0, &got, NULL) ? 0 : GetLastError();
    if (folder != INVALID_HANDLE_VALUE) CloseHandle(folder);
  }
  free(data);
  free(at);
  free(to);
  return error;
}

// The exit code of a program that ended within so many milliseconds, or -1.
int64_t rig_ended(uint32_t pid, uint32_t limit) {
  HANDLE program = OpenProcess(SYNCHRONIZE | PROCESS_QUERY_LIMITED_INFORMATION, FALSE, pid);
  DWORD code;
  BOOL ended = program && WaitForSingleObject(program, limit) == WAIT_OBJECT_0 && GetExitCodeProcess(program, &code);
  if (program) CloseHandle(program);
  return ended ? (int64_t)code : -1;
}

int32_t rig_input_waits(uint32_t limit) {
  HANDLE input = GetStdHandle(STD_INPUT_HANDLE);
  ULONGLONG end = GetTickCount64() + limit;
  DWORD waiting;
  while (PeekNamedPipe(input, NULL, 0, NULL, &waiting, NULL) && !waiting) {
    if (GetTickCount64() >= end) return 0;
    Sleep(20);
  }
  return 1;
}

// Swaps where a program that starts next writes its standard output: to standard error, and back.
void rig_output_to_errors(int32_t on) {
  static HANDLE output;
  if (on) {
    output = GetStdHandle(STD_OUTPUT_HANDLE);
    SetStdHandle(STD_OUTPUT_HANDLE, GetStdHandle(STD_ERROR_HANDLE));
  } else {
    SetStdHandle(STD_OUTPUT_HANDLE, output);
  }
}
#else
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
#endif

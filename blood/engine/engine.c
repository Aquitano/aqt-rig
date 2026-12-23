// Runs rig.ts in QuickJS for engine.blood. It never touches the disk: engine.blood gives each module
// the code names, and a module compiles as it comes. When a computed import() leads to one that was
// not given, the run stops with what is needed, Blood answers, and the run starts again. rig.ts has
// no clock, chance or environment, so a second run does what the first one did.
#include <stdbool.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <time.h>

#ifdef _WIN32
#include <windows.h>
#else
#include <sys/resource.h>
#endif

#include "quickjs.h"

#define EMBED(symbol, file)                                                                     \
  __asm__(".pushsection " RODATA "\n.globl " PREFIX #symbol "\n" PREFIX #symbol ":\n.incbin \"" \
          file "\"\n.byte 0\n.popsection\n");                                                   \
  extern const char symbol[]
#ifdef __APPLE__
#define PREFIX "_"
#define RODATA "__TEXT,__const"
#elif defined _WIN32
#define PREFIX ""
#define RODATA ".rdata,\"dr\""
#else
#define PREFIX ""
#define RODATA ".rodata"
#endif
EMBED(rig_prelude_js, "prelude.js");
EMBED(rig_describe_js, "describe.js");
EMBED(rig_start_js, "start.js");
EMBED(rig_helper_ts, "helper.ts");

#define MEMORY_LIMIT ((size_t)512 << 20)
#define STACK_LIMIT ((size_t)6 << 20)
#define PRINT_LIMIT ((size_t)1 << 20)

typedef struct {
  char *from, *specifier; // the import
  char *name, *refusal;   // where it leads, or why it is refused
} import;

typedef struct {
  char *name, *url, *file, *source;
  size_t len;
  bool typescript;
  bool used; // the code got to an import of it
} module;

typedef struct {
  char *data;
  size_t len, cap;
} text;

typedef struct rig {
  JSRuntime *rt;
  JSContext *ctx;
  import *imports;
  size_t import_count;
  module *modules;
  size_t module_count;
  text printed, result, stack;
  text needed;        // the module that imports and the specifier, each ended by a NUL
  text imports_found; // of the module given last: line, space, specifier, NUL
  size_t dropped;
  int64_t deadline_ns;
  bool timed_out;
} rig;

static void *grown(void *old, size_t size) {
  void *made = realloc(old, size);
  if (made) return made;
  fputs("aqt-rig: out of memory\n", stderr);
  exit(1);
}

static void add_text(text *t, const char *data, size_t len) {
  if (t->len + len + 1 > t->cap) {
    t->cap = (t->len + len + 1) * 2;
    t->data = grown(t->data, t->cap);
  }
  memcpy(t->data + t->len, data, len);
  t->len += len;
  t->data[t->len] = 0;
}

static void set_text(text *t, const char *data) {
  t->len = 0;
  add_text(t, data, strlen(data));
}

static char *copy(const char *data, size_t len) {
  char *made = grown(NULL, len + 1);
  memcpy(made, data, len);
  made[len] = 0;
  return made;
}

static int64_t now_ns(void) {
#ifdef _WIN32
  return (int64_t)GetTickCount64() * 1000000;
#else
  struct timespec t;
  clock_gettime(CLOCK_MONOTONIC, &t);
  return (int64_t)t.tv_sec * 1000000000 + t.tv_nsec;
#endif
}

static module *find_module(rig *r, const char *name) {
  for (size_t i = 0; i < r->module_count; i++)
    if (!strcmp(r->modules[i].name, name)) return &r->modules[i];
  return NULL;
}

static char *use_module(rig *r, const char *name) {
  module *m = find_module(r, name);
  if (m) m->used = true;
  return js_strdup(r->ctx, name);
}

// Whether a text of the engine holds half a surrogate pair, which UTF-8 cannot, so Blood never sees it as it is.
static bool has_half_character(const char *s) {
  for (; *s; s++)
    if ((unsigned char)s[0] == 0xED && (unsigned char)s[1] >= 0xA0) return true;
  return false;
}

static char *normalize(JSContext *ctx, const char *from, const char *specifier, void *opaque) {
  rig *r = opaque;
  if (!*from) return use_module(r, specifier); // the entry
  if (has_half_character(specifier)) {
    JS_ThrowPlainError(ctx, "aqt-rig: %s is not a path", specifier);
    return NULL;
  }
  for (size_t i = 0; i < r->import_count; i++) {
    import *m = &r->imports[i];
    if (strcmp(m->from, from) || strcmp(m->specifier, specifier)) continue;
    if (m->name) return use_module(r, m->name);
    JS_ThrowPlainError(ctx, "%s", m->refusal);
    return NULL;
  }
  if (!r->needed.len) {
    add_text(&r->needed, from, strlen(from) + 1);
    add_text(&r->needed, specifier, strlen(specifier) + 1);
  }
  JS_ThrowPlainError(ctx, "aqt-rig: not loaded yet");
  return NULL;
}

static void import_found(void *opaque, int line, const char *specifier) {
  rig *r = opaque;
  char at[16];
  add_text(&r->imports_found, at, (size_t)snprintf(at, sizeof at, "%d ", line));
  add_text(&r->imports_found, specifier, strlen(specifier) + 1);
}

// The module stays in the context, which finds it again by its name.
static JSModuleDef *compile(JSContext *ctx, const module *m) {
  int flags = JS_EVAL_TYPE_MODULE | JS_EVAL_FLAG_COMPILE_ONLY | (m->typescript ? JS_EVAL_FLAG_TYPESCRIPT : 0);
  JSValue compiled = JS_Eval(ctx, m->source, m->len, m->name, flags);
  if (JS_IsException(compiled)) return NULL;
  JSModuleDef *def = JS_VALUE_GET_PTR(compiled);
  JSValue meta = JS_GetImportMeta(ctx, def);
  const char *slash = strrchr(m->file, m->file[0] == '/' ? '/' : '\\');
  JS_SetPropertyStr(ctx, meta, "url", JS_NewString(ctx, m->url));
  JS_SetPropertyStr(ctx, meta, "filename", JS_NewString(ctx, m->file));
  JS_SetPropertyStr(ctx, meta, "dirname", JS_NewStringLen(ctx, m->file, slash ? (size_t)(slash - m->file) : 0));
  JS_FreeValue(ctx, meta);
  JS_FreeValue(ctx, compiled);
  return def;
}

// Asked for a module this context does not have: one that did not compile, whose error is thrown
// now that the code needs it, or one from before the run started again.
static JSModuleDef *load(JSContext *ctx, const char *name, void *opaque) {
  const module *m = find_module(opaque, name);
  if (m) return compile(ctx, m);
  JS_ThrowPlainError(ctx, "aqt-rig: %s was resolved but not given", name);
  return NULL;
}

static int interrupt(JSContext *ctx, void *opaque) {
  (void)ctx;
  rig *r = opaque;
  if (r->deadline_ns && now_ns() > r->deadline_ns) r->timed_out = true;
  return r->timed_out || r->needed.len > 0;
}

static JSValue print(JSContext *ctx, JSValueConst self, int argc, JSValueConst *argv) {
  (void)self;
  rig *r = JS_GetContextOpaque(ctx);
  size_t len;
  const char *line = argc > 0 ? JS_ToCStringLen(ctx, &len, argv[0]) : NULL;
  if (!line) return JS_EXCEPTION;
  size_t left = r->printed.len < PRINT_LIMIT ? PRINT_LIMIT - r->printed.len : 0;
  size_t kept = len < left ? len : left;
  add_text(&r->printed, line, kept);
  if (left > kept) add_text(&r->printed, "\n", 1);
  r->dropped += len - kept;
  JS_FreeCString(ctx, line);
  return JS_UNDEFINED;
}

// What an uncaught value says, and the stack of an error.
static void set_failure(rig *r, JSContext *ctx, JSValue thrown) {
  const char *said = JS_ToCString(ctx, thrown);
  if (!said) JS_FreeValue(ctx, JS_GetException(ctx));
  set_text(&r->result, said ? said : "rig.ts threw a value that has no text");
  JS_FreeCString(ctx, said);
  if (JS_IsError(thrown)) {
    JSValue stack = JS_GetPropertyStr(ctx, thrown, "stack");
    const char *frames = JS_IsString(stack) ? JS_ToCString(ctx, stack) : NULL;
    if (frames) set_text(&r->stack, frames);
    JS_FreeCString(ctx, frames);
    JS_FreeValue(ctx, stack);
  }
  JS_FreeValue(ctx, thrown);
}

static JSValue run_jobs(JSContext *ctx) {
  JSContext *at;
  int more;
  while ((more = JS_ExecutePendingJob(JS_GetRuntime(ctx), &at)) > 0) {}
  return more < 0 ? JS_EXCEPTION : JS_UNDEFINED;
}

static JSValue call_script(JSContext *ctx, const char *name, const char *code, int argc, JSValueConst *argv) {
  JSValue f = JS_Eval(ctx, code, strlen(code), name, JS_EVAL_TYPE_GLOBAL);
  if (JS_IsException(f)) return f;
  JSValue result = JS_Call(ctx, f, JS_UNDEFINED, argc, argv);
  JS_FreeValue(ctx, f);
  return result;
}

// JSON writes half a surrogate pair as \udXXX, and every other character that is no control as it is.
static JSValue refuse_half_characters(JSContext *ctx, JSValue json) {
  const char *text = JS_ToCString(ctx, json);
  bool found = false;
  for (const char *p = text; p && (p = strchr(p, '\\')); p += 2) found |= p[1] == 'u' && p[2] == 'd';
  JS_FreeCString(ctx, text);
  if (text && !found) return json;
  JS_FreeValue(ctx, json);
  return text ? JS_ThrowPlainError(ctx, "aqt-rig: a text in rig.ts holds half a character (a lone surrogate), which no file can hold") : JS_EXCEPTION;
}

static JSValue untestable(JSContext *ctx, JSValueConst self, int argc, JSValueConst *argv) {
  JS_SetUntestable(ctx, argv[0]);
  return JS_UNDEFINED;
}

// Runs the entry module and describe.js. The result is the plan as JSON, or an exception.
static JSValue evaluate(JSContext *ctx, const char *entry) {
  JSValue mark = JS_NewCFunction(ctx, untestable, "untestable", 1);
  JSValue sites = call_script(ctx, "/aqt-rig/start.js", rig_start_js, 1, (JSValueConst[]){mark});
  JS_FreeValue(ctx, mark);
  if (JS_IsException(sites)) return sites;
  JSValue say = JS_NewCFunction(ctx, print, "print", 1);
  JSValue started = call_script(ctx, "/aqt-rig/prelude.js", rig_prelude_js, 2, (JSValueConst[]){say, sites});
  JS_FreeValue(ctx, say);
  JSValue result = started, plan = JS_UNDEFINED, space = JS_UNDEFINED;
  if (JS_IsException(started)) goto done;

  JSValue loading = JS_LoadModule(ctx, "", entry, JS_UNDEFINED);
  if (JS_IsException(loading) || JS_IsException(run_jobs(ctx))) {
    JS_FreeValue(ctx, loading);
    result = JS_EXCEPTION;
    goto done;
  }
  JSPromiseStateEnum state = JS_PromiseState(ctx, loading);
  space = JS_PromiseResult(ctx, loading);
  JS_FreeValue(ctx, loading);
  if (state == JS_PROMISE_REJECTED) {
    result = JS_Throw(ctx, space);
    space = JS_UNDEFINED;
    goto done;
  }
  if (state == JS_PROMISE_PENDING) {
    result = JS_ThrowPlainError(ctx, "%s waits for something that never happens", entry);
    goto done;
  }
  plan = call_script(ctx, "/aqt-rig/describe.js", rig_describe_js, 2, (JSValueConst[]){space, sites});
  if (JS_IsException(plan) || JS_IsException(run_jobs(ctx))) {
    result = JS_EXCEPTION;
    goto done;
  }
  if (!JS_IsFunction(ctx, plan)) {
    result = JS_ThrowPlainError(ctx, "aqt-rig: rig.ts must export default rig({ profiles: ... })");
    goto done;
  }
  JSValue described = JS_Call(ctx, plan, JS_UNDEFINED, 0, NULL);
  if (JS_IsException(described)) {
    result = described;
    goto done;
  }
  result = JS_JSONStringify(ctx, described, JS_UNDEFINED, JS_UNDEFINED);
  JS_FreeValue(ctx, described);
  if (!JS_IsException(result)) result = refuse_half_characters(ctx, result);
done:
  JS_FreeValue(ctx, plan);
  JS_FreeValue(ctx, space);
  JS_FreeValue(ctx, sites);
  return result;
}

// The stack of the thread is what the system gives it, so the engine stops well before its end.
static size_t stack_limit(void) {
#ifdef _WIN32
  return (size_t)512 << 10;
#else
  struct rlimit stack;
  if (getrlimit(RLIMIT_STACK, &stack) || stack.rlim_cur == RLIM_INFINITY) return STACK_LIMIT;
  size_t most = (size_t)stack.rlim_cur / 4 * 3;
  return most < STACK_LIMIT ? most : STACK_LIMIT;
#endif
}

static void stop_engine(rig *r) {
  if (r->ctx) JS_FreeContext(r->ctx);
  if (r->rt) JS_FreeRuntime(r->rt);
  r->ctx = NULL;
  r->rt = NULL;
}

static bool start_engine(rig *r) {
  r->rt = JS_NewRuntime();
  if (!r->rt) return false;
  JS_SetMemoryLimit(r->rt, MEMORY_LIMIT);
  JS_SetMaxStackSize(r->rt, stack_limit());
  JS_SetInterruptHandler(r->rt, interrupt, r);
  JS_SetModuleLoaderFunc(r->rt, normalize, load, r);
  JS_SetImportFoundFunc(r->rt, import_found);
  r->ctx = JS_NewContext(r->rt);
  if (r->ctx) JS_SetContextOpaque(r->ctx, r);
  return r->ctx != NULL;
}

void rig_close(rig *r) {
  stop_engine(r);
  for (size_t i = 0; i < r->import_count; i++) {
    free(r->imports[i].from);
    free(r->imports[i].specifier);
    free(r->imports[i].name);
    free(r->imports[i].refusal);
  }
  for (size_t i = 0; i < r->module_count; i++) {
    free(r->modules[i].name);
    free(r->modules[i].url);
    free(r->modules[i].file);
    free(r->modules[i].source);
  }
  free(r->imports);
  free(r->modules);
  free(r->printed.data);
  free(r->result.data);
  free(r->stack.data);
  free(r->needed.data);
  free(r->imports_found.data);
  free(r);
}

rig *rig_open(void) {
  rig *r = grown(NULL, sizeof *r);
  *r = (rig){0};
  if (start_engine(r)) return r;
  rig_close(r);
  return NULL;
}

// Answers an import: with the module it names, or, when refused, with the message to throw.
void rig_answer(rig *r, const char *from, size_t from_len, const char *specifier, size_t specifier_len, const char *answer,
                size_t answer_len, int32_t refused) {
  r->imports = grown(r->imports, (r->import_count + 1) * sizeof(import));
  char *said = copy(answer, answer_len);
  r->imports[r->import_count++] = (import){copy(from, from_len), copy(specifier, specifier_len), refused ? NULL : said, refused ? said : NULL};
}

// Gives a module its source, and leaves what it imports in rig_text(IMPORTS). Code that does not
// compile only fails the run that gets to it.
void rig_module(rig *r, const char *name, size_t name_len, const char *url, size_t url_len, const char *file, size_t file_len,
                const char *source, size_t source_len, int32_t typescript) {
  r->modules = grown(r->modules, (r->module_count + 1) * sizeof(module));
  module *m = &r->modules[r->module_count++];
  *m = (module){copy(name, name_len), copy(url, url_len), copy(file, file_len), copy(source, source_len), source_len, typescript, false};
  r->imports_found.len = 0;
  if (!compile(r->ctx, m)) JS_FreeValue(r->ctx, JS_GetException(r->ctx));
}

enum { DONE, FAILED, NEEDS, TIMED_OUT };

int32_t rig_run(rig *r, const char *entry, size_t entry_len, int64_t limit_ns) {
  r->printed.len = r->result.len = r->stack.len = r->needed.len = r->dropped = 0;
  r->timed_out = false;
  if (!r->deadline_ns) r->deadline_ns = now_ns() + limit_ns; // one limit for every start of this run
  for (size_t i = 0; i < r->module_count; i++) r->modules[i].used = false;

  char *name = copy(entry, entry_len);
  JSContext *ctx = r->ctx;
  JSValue value = evaluate(ctx, name);
  free(name);
  int32_t outcome = DONE;
  if (JS_IsException(value)) {
    outcome = FAILED;
    set_failure(r, ctx, JS_GetException(ctx));
  } else {
    size_t len;
    const char *json = JS_ToCStringLen(ctx, &len, value);
    if (json) add_text(&r->result, json, len);
    JS_FreeCString(ctx, json);
    JS_FreeValue(ctx, value);
  }
  if (r->timed_out) return TIMED_OUT;
  if (!r->needed.len) return outcome;
  stop_engine(r);
  if (start_engine(r)) return NEEDS;
  set_text(&r->result, "the JavaScript engine could not start");
  return FAILED;
}

enum { RESULT, PRINTED, NEEDED, HELPER_SOURCE, USED, IMPORTS, STACK };

// Copies one of the texts into out, as much as fits, and returns its whole length.
uint64_t rig_text(rig *r, int32_t which, char *out, size_t cap) {
  text used = {0};
  const char *data = "";
  size_t len = 0;
  switch (which) {
  case RESULT: data = r->result.data, len = r->result.len; break;
  case STACK: data = r->stack.data, len = r->stack.len; break;
  case PRINTED: data = r->printed.data, len = r->printed.len; break;
  case NEEDED: data = r->needed.data, len = r->needed.len; break;
  case IMPORTS: data = r->imports_found.data, len = r->imports_found.len; break;
  case HELPER_SOURCE: data = rig_helper_ts, len = strlen(rig_helper_ts); break;
  case USED:
    for (size_t i = 0; i < r->module_count; i++) {
      if (!r->modules[i].used) continue;
      add_text(&used, r->modules[i].name, strlen(r->modules[i].name) + 1);
    }
    data = used.data, len = used.len;
    break;
  }
  size_t n = len < cap ? len : cap;
  if (n) memcpy(out, data, n);
  free(used.data);
  return len;
}

uint64_t rig_dropped(rig *r) { return r->dropped; }

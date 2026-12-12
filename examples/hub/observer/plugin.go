package main

/*
#include <stdint.h>
#include <stdlib.h>

// CLIProxyAPI's v1 plugin ABI. The observer doesn't use host callbacks.
typedef struct { void *ptr; size_t len; } buffer;
typedef struct {
    uint32_t version;
    int (*call)(char*, uint8_t*, size_t, buffer*);
    void (*release)(void*, size_t);
    void (*shutdown)(void);
} plugin;
extern int observe(char*, uint8_t*, size_t, buffer*);
extern void stopObserver(void);
static void release(void *ptr, size_t len) { free(ptr); }
static void bindObserver(plugin *p) {
    p->version = 1;
    p->call = observe;
    p->release = release;
    p->shutdown = stopObserver;
}
*/
import "C"

import (
	"sync/atomic"
	"unsafe"
)

func main() {}

var active atomic.Pointer[observer]

//export cliproxy_plugin_init
func cliproxy_plugin_init(_ unsafe.Pointer, p *C.plugin) C.int {
	if p == nil {
		return 1
	}
	C.bindObserver(p)
	return 0
}

//export stopObserver
func stopObserver() {
	if old := active.Swap(nil); old != nil {
		old.stop()
	}
}

//export observe
func observe(method *C.char, data *C.uint8_t, size C.size_t, out *C.buffer) C.int {
	if method == nil || out == nil {
		return 1
	}
	const ok = `{"ok":true,"result":{}}`
	response := ok
	switch C.GoString(method) {
	case "plugin.register", "plugin.reconfigure":
		next, err := startObserver()
		if err != nil {
			response = `{"ok":false,"error":{"code":"configuration","message":"Set RIG_HUB_URL and RIG_HUB_OBSERVER_TOKEN_FILE for rig-hub"}}`
		} else {
			if old := active.Swap(next); old != nil {
				old.stop()
			}
			response = `{"ok":true,"result":{"schema_version":1,"metadata":{"Name":"rig-hub","Version":"1.0.0","Author":"Rig Hub","GitHubRepository":"https://github.com/Aquitano/aqt-rig","ConfigFields":[]},"capabilities":{"usage_plugin":true}}}`
		}
	case "plugin.shutdown":
		stopObserver()
	case "usage.handle":
		if dst := active.Load(); dst != nil {
			if data == nil || size > 1<<20 {
				dst.dropped.Add(1)
			} else {
				dst.record(unsafe.Slice((*byte)(unsafe.Pointer(data)), int(size)))
			}
		}
	default:
		response = `{"ok":false,"error":{"code":"unknown_method","message":"Unsupported observer method"}}`
	}
	out.ptr = C.CBytes([]byte(response))
	out.len = C.size_t(len(response))
	return 0
}

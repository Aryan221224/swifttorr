package main

/*
#cgo LDFLAGS: -llog
#include <stdlib.h>
#include <string.h>
// calls Core.onNative(method, data) in the app; the result is malloc'ed
extern void* swtBridge(const char* method, const void* data, int n, int* outN);
*/
import "C"

import "unsafe"

func main() {} // the app loads this as a library

func init() {
	bridge = func(method string, arg []byte) []byte {
		m := C.CString(method)
		defer C.free(unsafe.Pointer(m))
		var p unsafe.Pointer
		if len(arg) > 0 {
			p = C.CBytes(arg)
			defer C.free(p)
		}
		var n C.int
		r := C.swtBridge(m, p, C.int(len(arg)), &n)
		if r == nil {
			return nil
		}
		defer C.free(r)
		return C.GoBytes(r, n)
	}
}

// swtCall is Core.nativeCall in the app (see jni_android.c).
//
//export swtCall
func swtCall(method *C.char, data unsafe.Pointer, n C.int, outN *C.int) unsafe.Pointer {
	out := mobileCallBytes(C.GoString(method), C.GoBytes(data, n))
	*outN = C.int(len(out))
	return C.CBytes(out)
}

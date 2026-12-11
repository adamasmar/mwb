//go:build darwin

package clipboard

/*
#cgo CFLAGS: -x objective-c -fobjc-arc
#cgo LDFLAGS: -framework AppKit
#include <AppKit/AppKit.h>
#include <stdlib.h>

static long pbChangeCount(void) {
	return (long)[[NSPasteboard generalPasteboard] changeCount];
}

// pbGetString returns a malloc'd UTF-8 copy of the clipboard text, or NULL.
static char *pbGetString(void) {
	@autoreleasepool {
		NSString *s = [[NSPasteboard generalPasteboard] stringForType:NSPasteboardTypeString];
		if (s == nil) return NULL;
		return strdup([s UTF8String]);
	}
}

static long pbSetString(const char *s) {
	@autoreleasepool {
		NSPasteboard *pb = [NSPasteboard generalPasteboard];
		[pb clearContents];
		[pb setString:[NSString stringWithUTF8String:s] forType:NSPasteboardTypeString];
		return (long)[pb changeCount];
	}
}

// pbGetFiles returns a malloc'd newline-separated list of the file paths on
// the clipboard, or NULL when it holds no files.
static char *pbGetFiles(void) {
	@autoreleasepool {
		NSArray *urls = [[NSPasteboard generalPasteboard] readObjectsForClasses:@[[NSURL class]]
			options:@{NSPasteboardURLReadingFileURLsOnlyKey: @YES}];
		if (urls.count == 0) return NULL;
		NSMutableArray *paths = [NSMutableArray array];
		for (NSURL *u in urls) [paths addObject:u.path];
		return strdup([[paths componentsJoinedByString:@"\n"] UTF8String]);
	}
}

static long pbSetFile(const char *path) {
	@autoreleasepool {
		NSURL *u = [NSURL fileURLWithPath:[NSString stringWithUTF8String:path]];
		NSPasteboard *pb = [NSPasteboard generalPasteboard];
		[pb clearContents];
		if (![pb writeObjects:@[u]]) return -1;
		return (long)[pb changeCount];
	}
}

static long pbSetImage(const void *data, long n) {
	@autoreleasepool {
		NSImage *img = [[NSImage alloc] initWithData:[NSData dataWithBytes:data length:n]];
		if (img == nil) return -1;
		NSPasteboard *pb = [NSPasteboard generalPasteboard];
		[pb clearContents];
		[pb writeObjects:@[img]];
		return (long)[pb changeCount];
	}
}
*/
import "C"

import (
	"errors"
	"strings"
	"unsafe"
)

type pasteboard struct{}

func newPasteboard() (systemClipboard, error) { return pasteboard{}, nil }

func (pasteboard) changeCount() int64 { return int64(C.pbChangeCount()) }

func (pasteboard) text() (string, bool) {
	cs := C.pbGetString()
	if cs == nil {
		return "", false
	}
	defer C.free(unsafe.Pointer(cs))
	return C.GoString(cs), true
}

func (pasteboard) setText(s string) int64 {
	cs := C.CString(strings.ReplaceAll(s, "\x00", ""))
	defer C.free(unsafe.Pointer(cs))
	return int64(C.pbSetString(cs))
}

func (pasteboard) setImage(b []byte) (int64, error) {
	if len(b) == 0 {
		return 0, errors.New("empty image")
	}
	p := C.CBytes(b)
	defer C.free(p)
	n := C.pbSetImage(p, C.long(len(b)))
	if n < 0 {
		return 0, errors.New("unsupported image format")
	}
	return int64(n), nil
}

func (pasteboard) files() []string {
	cs := C.pbGetFiles()
	if cs == nil {
		return nil
	}
	defer C.free(unsafe.Pointer(cs))
	return strings.Split(C.GoString(cs), "\n")
}

func (pasteboard) setFile(path string) (int64, error) {
	cs := C.CString(path)
	defer C.free(unsafe.Pointer(cs))
	n := C.pbSetFile(cs)
	if n < 0 {
		return 0, errors.New("could not put file on clipboard")
	}
	return int64(n), nil
}

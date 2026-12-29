//go:build darwin && cgo

package codex

/*
#cgo LDFLAGS: -framework AppKit -framework CoreGraphics -framework Foundation -framework CoreFoundation
#include <stdlib.h>
#include <libproc.h>
int tapitUnixPeer(int client, int service, const char *path);
int tapitChildren(int parent,int *children,int capacity);
int tapitChildKind(int parent,int pid);
int tapitDesktop(void);
int tapitQuit(int pid, int restored);
int tapitOpen(const char *environment,int foreground);
long long tapitBoot(void);
*/
import "C"
import (
	"errors"
	"unsafe"

	"tapit/internal/agents"
)

func desktopPID() int { return int(C.tapitDesktop()) }
func bootTime() int64 { return int64(C.tapitBoot()) }

var errStarting = errors.New("Desktop has not finished launching")

func requestQuit(pid int, restored bool) error {
	guard := 0
	if restored {
		guard = 1
	}
	return quitDesktop(pid, guard)
}

func quitDesktop(pid, guard int) error {
	if pid <= 0 {
		return errPrivate
	}
	switch C.tapitQuit(C.int(pid), C.int(guard)) {
	case 1:
		return nil
	case -2:
		return errStarting
	default:
		return errors.New("Desktop is not eligible for a normal restart or did not quit")
	}
}
func openDesktop(url string, foreground bool, env agents.LaunchEnv) error {
	data, err := desktopEnvironment(url, env)
	if err != nil {
		return err
	}
	activate := 0
	if foreground {
		activate = 1
	}
	str := C.CString(data)
	defer C.free(unsafe.Pointer(str))
	if C.tapitOpen(str, C.int(activate)) <= 0 {
		return errors.New("could not open the original Desktop application")
	}
	return nil
}

// Keep quit/restore guards conservative even when a desktop is attached
// to our service. Sharing a socket does not make other work safe to stop.
func backends(pid int) []int {
	var found []int
	if !walkDesktop(pid, func(_, child int, codex bool) {
		if codex {
			found = append(found, child)
		}
	}) {
		return []int{-1}
	}
	return found
}

func desktopExecutable(pid int) string {
	var buf [C.PROC_PIDPATHINFO_MAXSIZE]byte
	n := int(C.proc_pidpath(C.int(pid), unsafe.Pointer(&buf[0]), C.uint(len(buf))))
	if n <= 0 || n >= len(buf) {
		return ""
	}
	return string(buf[:n])
}

func serverChild(job, service int) bool {
	return job > 1 && service > 1 && C.tapitChildKind(C.int(job), C.int(service)) == 2
}

func unixPeer(client, service int, path string) bool {
	name := C.CString(path)
	defer C.free(unsafe.Pointer(name))
	return C.tapitUnixPeer(C.int(client), C.int(service), name) == 1
}

// Fail closed on an incomplete or changing tree.
func walkDesktop(pid int, visit func(parent, child int, codex bool)) bool {
	if pid <= 1 || !alive(pid) {
		return false
	}
	queue := []int{pid}
	seen := map[int]bool{pid: true}
	for len(queue) > 0 {
		parent := queue[0]
		queue = queue[1:]
		children := make([]C.int, 32)
		for {
			count := int(C.tapitChildren(C.int(parent), &children[0], C.int(len(children))))
			if count < 0 || count > len(children) {
				return false
			}
			if count < len(children) {
				children = children[:count]
				break
			}
			if len(children) >= 4096 {
				return false
			}
			children = make([]C.int, 2*len(children))
		}
		for _, ch := range children {
			child := int(ch)
			if child <= 1 || seen[child] || len(seen) >= 4096 {
				return false
			}
			seen[child] = true
			kind := C.tapitChildKind(C.int(parent), ch)
			switch kind {
			case -1:
				return false
			case 0:
				continue // exited or reparented
			}
			visit(parent, child, kind == 2)
			queue = append(queue, child)
		}
	}
	return alive(pid)
}

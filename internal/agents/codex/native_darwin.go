//go:build darwin && cgo

package codex

/*
#cgo LDFLAGS: -framework AppKit -framework CoreGraphics -framework Foundation -framework CoreFoundation
#include <stdlib.h>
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

// Fail closed if the process tree cannot be inspected during a handoff.
// Large or rapidly changing trees are not evidence that Desktop is idle.
func backends(pid int) []int {
	if pid <= 1 || !alive(pid) {
		return []int{-1}
	}
	queue := []int{pid}
	seen := map[int]bool{pid: true}
	var found []int
	for len(queue) > 0 {
		parent := queue[0]
		queue = queue[1:]
		children := make([]C.int, 32)
		for {
			count := int(C.tapitChildren(C.int(parent), &children[0], C.int(len(children))))
			if count < 0 || count > len(children) {
				return []int{-1}
			}
			if count < len(children) {
				children = children[:count]
				break
			}
			if len(children) >= 4096 {
				return []int{-1}
			}
			children = make([]C.int, 2*len(children))
		}
		for _, ch := range children {
			child := int(ch)
			if child <= 1 || seen[child] || len(seen) >= 4096 {
				return []int{-1}
			}
			seen[child] = true
			switch C.tapitChildKind(C.int(parent), ch) {
			case -1:
				return []int{-1}
			case 0:
				continue // exited or reparented
			case 2:
				found = append(found, child)
			}
			queue = append(queue, child)
		}
	}
	if !alive(pid) {
		return []int{-1}
	}
	return found
}

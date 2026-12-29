//go:build darwin && cgo

package codex

/*
#cgo LDFLAGS: -framework AppKit -framework Foundation -framework CoreFoundation
#include <stdlib.h>
#include <libproc.h>
int tapitUnixPeer(int client, int service, const char *path);
int tapitChildKind(int parent,int pid);
int tapitDesktop(void);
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

func openDesktop(path string, env agents.LaunchEnv) error {
	data, err := desktopEnvironment(path, env)
	if err != nil {
		return err
	}
	str := C.CString(data)
	defer C.free(unsafe.Pointer(str))
	if C.tapitOpen(str, 1) <= 0 {
		return errors.New("could not open the original Desktop application")
	}
	return nil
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

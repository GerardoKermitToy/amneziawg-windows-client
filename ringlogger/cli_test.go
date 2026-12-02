/* SPDX-License-Identifier: MIT */

package ringlogger

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"unsafe"

	tunnelRinglogger "github.com/amnezia-vpn/amneziawg-windows/v3/ringlogger"
	"golang.org/x/sys/windows"
)

func testMappingName(t *testing.T) string {
	t.Helper()
	return fmt.Sprintf(`Local\AmneziaWG-Log-Test-%d-%s`, os.Getpid(), strings.ReplaceAll(t.Name(), "/", "-"))
}

func testRinglogger(t *testing.T, name, tag string) *Ringlogger {
	t.Helper()
	rl, err := NewRinglogger(name, tag)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { rl.Close() })
	return rl
}

func TestSharedMemoryWithoutFiles(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	name := testMappingName(t)
	one := testRinglogger(t, name, "MGR")
	fmt.Fprintln(one, "manager entry")
	two := testRinglogger(t, name, "TUN")
	fmt.Fprintln(two, "tunnel entry")

	var out bytes.Buffer
	if err := DumpTo(name, &out, false); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"[MGR] manager entry", "[TUN] tunnel entry"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("dump %q is missing %q", out.String(), want)
		}
	}
	files, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 0 {
		t.Fatalf("logging created files: %v", files)
	}
}

func TestBufferLifetime(t *testing.T) {
	name := testMappingName(t)
	writer := testRinglogger(t, name, "MGR")
	fmt.Fprintln(writer, "retained while a reader exists")
	reader, err := openRinglogger(name, "GUI")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { reader.Close() })
	writer.Close()

	writer = testRinglogger(t, name, "TUN")
	lines, _ := writer.FollowFromCursor(CursorAll)
	if len(lines) != 1 || lines[0].Line != "[MGR] retained while a reader exists" {
		t.Fatalf("reopened buffer = %v", lines)
	}
	writer.Close()
	reader.Close()
	if err := DumpTo(name, io.Discard, false); !errors.Is(err, windows.ERROR_FILE_NOT_FOUND) {
		t.Fatalf("dump after last close = %v, want file not found", err)
	}
	writer = testRinglogger(t, name, "MGR")
	lines, _ = writer.FollowFromCursor(CursorAll)
	if len(lines) != 0 {
		t.Fatalf("new buffer contains old logs: %v", lines)
	}
}

func TestExportedHandleIsReadOnly(t *testing.T) {
	writer := testRinglogger(t, "", "MGR")
	fmt.Fprintln(writer, "shared with UI")
	handle, err := writer.ExportInheritableMappingHandle()
	if err != nil {
		t.Fatal(err)
	}
	reader, err := NewRingloggerFromInheritedMappingHandle(strconv.FormatUint(uint64(handle), 10), "GUI")
	if err != nil {
		windows.CloseHandle(handle)
		t.Fatal(err)
	}
	t.Cleanup(func() { reader.Close() })
	lines, _ := reader.FollowFromCursor(CursorAll)
	if len(lines) != 1 || lines[0].Line != "[MGR] shared with UI" {
		t.Fatalf("inherited buffer = %v", lines)
	}
	if _, err := reader.Write([]byte("not allowed")); !errors.Is(err, io.ErrShortWrite) {
		t.Fatalf("write through reader = %v", err)
	}
	view, err := windows.MapViewOfFile(handle, windows.FILE_MAP_WRITE, 0, 0, 0)
	if err == nil {
		windows.UnmapViewOfFile(view)
		t.Fatal("exported handle allowed a writable view")
	}
	if !errors.Is(err, windows.ERROR_ACCESS_DENIED) {
		t.Fatalf("writable view error = %v, want access denied", err)
	}
}

func TestConcurrentWriters(t *testing.T) {
	const writers, perWriter = 8, 32
	name := testMappingName(t)
	type result struct {
		logger *Ringlogger
		err    error
	}
	results := make(chan result, writers)
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := 0; i < writers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			rl, err := NewRinglogger(name, fmt.Sprintf("W%d", i))
			if err == nil {
				for j := 0; j < perWriter; j++ {
					if _, err = fmt.Fprintf(rl, "entry %d", j); err != nil {
						break
					}
				}
			}
			results <- result{rl, err}
		}(i)
	}
	close(start)
	wg.Wait()
	close(results)
	var reader *Ringlogger
	for result := range results {
		if result.logger != nil {
			rl := result.logger
			t.Cleanup(func() { rl.Close() })
			reader = rl
		}
		if result.err != nil {
			t.Error(result.err)
		}
	}
	if t.Failed() {
		return
	}
	lines, _ := reader.FollowFromCursor(CursorAll)
	if len(lines) != writers*perWriter {
		t.Fatalf("got %d lines, want %d", len(lines), writers*perWriter)
	}
}

func TestRingbufferWrapAndFollow(t *testing.T) {
	rl := testRinglogger(t, "", "TXT")
	for i := 0; i < maxLines+3; i++ {
		fmt.Fprintf(rl, "entry %d", i)
	}
	lines, cursor := rl.FollowFromCursor(CursorAll)
	if len(lines) != maxLines || lines[0].Line != "[TXT] entry 3" || lines[maxLines-1].Line != fmt.Sprintf("[TXT] entry %d", maxLines+2) {
		t.Fatalf("incorrect ringbuffer contents: %d lines", len(lines))
	}
	fmt.Fprintln(rl, "next entry")
	lines, _ = rl.FollowFromCursor(cursor)
	if len(lines) != 1 || lines[0].Line != "[TXT] next entry" {
		t.Fatalf("follow = %v", lines)
	}
}

type followTestWriter struct {
	logger *Ringlogger
	output bytes.Buffer
	writes int
}

func (w *followTestWriter) Write(p []byte) (int, error) {
	w.output.Write(p)
	w.writes++
	if w.writes == 1 {
		fmt.Fprintln(w.logger, "live entry")
		return len(p), nil
	}
	return 0, io.EOF
}

func TestDumpFollow(t *testing.T) {
	name := testMappingName(t)
	rl := testRinglogger(t, name, "TXT")
	fmt.Fprintln(rl, "initial entry")
	out := &followTestWriter{logger: rl}
	if err := DumpTo(name, out, true); err != nil {
		t.Fatal(err)
	}
	if out.writes != 2 || !strings.Contains(out.output.String(), "initial entry") || !strings.Contains(out.output.String(), "live entry") {
		t.Fatalf("follow output = %q", out.output.String())
	}
}

func TestReadOnlyUninitializedMapping(t *testing.T) {
	handle, err := windows.CreateFileMapping(windows.InvalidHandle, nil, windows.PAGE_READWRITE, 0, uint32(unsafe.Sizeof(logMem{})), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(handle)
	_, err = newRingloggerFromMappingHandle(handle, "GUI", windows.FILE_MAP_READ)
	if !errors.Is(err, windows.ERROR_INVALID_DATA) {
		t.Fatalf("uninitialized mapping error = %v, want invalid data", err)
	}
}

func TestInvalidTag(t *testing.T) {
	if _, err := NewRinglogger("", "TOOLONG"); !errors.Is(err, windows.ERROR_LABEL_TOO_LONG) {
		t.Fatalf("invalid tag error = %v", err)
	}
}

func TestSeparateProcesses(t *testing.T) {
	name := testMappingName(t)
	logger := testRinglogger(t, name, "MGR")
	cmd := exec.Command(os.Args[0], "-test.run=^TestLogProcessHelper$")
	cmd.Env = append(os.Environ(), "AMNEZIAWG_LOG_TEST_MODE=write", "AMNEZIAWG_LOG_TEST_MAPPING="+name)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("writer process: %v\n%s", err, output)
	}
	lines, _ := logger.FollowFromCursor(CursorAll)
	if len(lines) != 1 || lines[0].Line != "[TUN] entry from another process" {
		t.Fatalf("cross-process write = %v", lines)
	}

	handle, err := logger.ExportInheritableMappingHandle()
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(handle)
	cmd = exec.Command(os.Args[0], "-test.run=^TestLogProcessHelper$")
	cmd.Env = append(os.Environ(), "AMNEZIAWG_LOG_TEST_MODE=read", "AMNEZIAWG_LOG_TEST_HANDLE="+strconv.FormatUint(uint64(handle), 10))
	cmd.SysProcAttr = &syscall.SysProcAttr{AdditionalInheritedHandles: []syscall.Handle{syscall.Handle(handle)}}
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("reader process: %v\n%s", err, output)
	} else if !bytes.Contains(output, []byte("[TUN] entry from another process")) {
		t.Fatalf("cross-process read = %q", output)
	}
}

func TestTunnelLoggerBypassesFileInitializer(t *testing.T) {
	cmd := exec.Command(os.Args[0], "-test.run=^TestLogProcessHelper$")
	cmd.Env = append(os.Environ(), "AMNEZIAWG_LOG_TEST_MODE=tunnel")
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("tunnel logger process: %v\n%s", err, output)
	}
}

// Run global-logger and inherited-handle checks in a child to avoid changing
// the test runner's logging destination or leaking its runtime output handler.
func TestLogProcessHelper(t *testing.T) {
	switch os.Getenv("AMNEZIAWG_LOG_TEST_MODE") {
	case "write":
		rl := testRinglogger(t, os.Getenv("AMNEZIAWG_LOG_TEST_MAPPING"), "TUN")
		fmt.Fprintln(rl, "entry from another process")
	case "read":
		rl, err := NewRingloggerFromInheritedMappingHandle(os.Getenv("AMNEZIAWG_LOG_TEST_HANDLE"), "GUI")
		if err != nil {
			t.Fatal(err)
		}
		defer rl.Close()
		if _, err := rl.WriteTo(os.Stdout); err != nil {
			t.Fatal(err)
		}
	case "tunnel":
		Global = testRinglogger(t, "", "TUN")
		previousWriter := log.Writer()
		log.SetOutput(Global)
		defer log.SetOutput(previousWriter)
		if err := InitTunnelLogger(); err != nil {
			t.Fatal(err)
		}
		defer tunnelRinglogger.Global.Close()
		dependencyLogger := tunnelRinglogger.Global
		if err := tunnelRinglogger.InitGlobalLogger("TUN"); err != nil {
			t.Fatal(err)
		}
		if tunnelRinglogger.Global != dependencyLogger || log.Writer() != Global {
			t.Fatal("dependency replaced the in-memory logger")
		}
		log.Print("tunnel output remains in memory")
		var output bytes.Buffer
		if _, err := dependencyLogger.WriteTo(&output); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(output.String(), "tunnel output remains in memory") {
			t.Fatalf("dependency view = %q", output.String())
		}
	}
}

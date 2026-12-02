/* SPDX-License-Identifier: MIT
 *
 * Copyright (C) 2019-2022 WireGuard LLC. All Rights Reserved.
 */

package ringlogger

import (
	"errors"
	"fmt"
	"io"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var openFileMapping = windows.NewLazySystemDLL("kernel32.dll").NewProc("OpenFileMappingW")

func openRinglogger(mappingName, tag string) (*Ringlogger, error) {
	name, err := windows.UTF16PtrFromString(mappingName)
	if err != nil {
		return nil, err
	}
	handle, _, err := openFileMapping.Call(uintptr(windows.FILE_MAP_READ), 0, uintptr(unsafe.Pointer(name)))
	if handle == 0 {
		return nil, err
	}
	mapping := windows.Handle(handle)
	rl, err := newRingloggerFromMappingHandle(mapping, tag, windows.FILE_MAP_READ)
	if err != nil {
		windows.CloseHandle(mapping)
		return nil, err
	}
	return rl, nil
}

func DumpTo(mappingName string, out io.Writer, continuous bool) error {
	rl, err := openRinglogger(mappingName, "DMP")
	if err != nil {
		return err
	}
	defer rl.Close()
	if !continuous {
		_, err = rl.WriteTo(out)
		if err != nil {
			return err
		}
	} else {
		cursor := CursorAll
		for {
			var items []FollowLine
			items, cursor = rl.FollowFromCursor(cursor)
			for _, item := range items {
				_, err = fmt.Fprintf(out, "%s: %s\n", item.Stamp.Format("2006-01-02 15:04:05.000000"), item.Line)
				if errors.Is(err, io.EOF) {
					return nil
				} else if err != nil {
					return err
				}
			}
			time.Sleep(time.Millisecond * 100)
		}
	}
	return nil
}

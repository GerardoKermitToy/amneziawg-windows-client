/* SPDX-License-Identifier: MIT */

package ringlogger

import (
	"strconv"

	tunnelRinglogger "github.com/amnezia-vpn/amneziawg-windows/v3/ringlogger"
	"golang.org/x/sys/windows"
)

// InitTunnelLogger must run before tunnel.Run. The tunnel module has its own
// global logger, whose default initializer would otherwise reopen log.bin.
func InitTunnelLogger() error {
	if err := InitGlobalLogger("TUN"); err != nil {
		return err
	}
	if tunnelRinglogger.Global != nil {
		return nil
	}
	handle, err := Global.ExportInheritableMappingHandle()
	if err != nil {
		return err
	}
	// Give the dependency a real view of the same buffer so its initializer
	// takes the already-initialized path. Our Global remains the log writer
	// and the runtime output handler; the dependency only needs a read view.
	tunnelRinglogger.Global, err = tunnelRinglogger.NewRingloggerFromInheritedMappingHandle(strconv.FormatUint(uint64(handle), 10), "TUN")
	if err != nil {
		windows.CloseHandle(handle)
	}
	return err
}

/* SPDX-License-Identifier: MIT
 *
 * Copyright (C) 2019-2022 WireGuard LLC. All Rights Reserved.
 */

package manager

import (
	"errors"
	"log"
	"os"
	"strings"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"

	"github.com/amnezia-vpn/amneziawg-windows/v3/conf"
	"github.com/amnezia-vpn/amneziawg-windows/v3/services"
)

var cachedServiceManager *mgr.Mgr

func serviceManager() (*mgr.Mgr, error) {
	if cachedServiceManager != nil {
		return cachedServiceManager, nil
	}
	m, err := mgr.Connect()
	if err != nil {
		return nil, err
	}
	cachedServiceManager = m
	return cachedServiceManager, nil
}

var ErrManagerAlreadyRunning = errors.New("Manager already installed and running")

func InstallManager() error {
	m, err := serviceManager()
	if err != nil {
		return err
	}
	path, err := os.Executable()
	if err != nil {
		return err
	}

	// TODO: Do we want to bail if executable isn't being run from the right location?

	serviceName := "AmneziaWGManager"
	service, err := m.OpenService(serviceName)
	if err == windows.ERROR_SERVICE_DOES_NOT_EXIST {
		config := mgr.Config{
			ServiceType:  windows.SERVICE_WIN32_OWN_PROCESS,
			StartType:    mgr.StartAutomatic,
			ErrorControl: mgr.ErrorNormal,
			DisplayName:  "AmneziaWG Manager",
		}
		service, err = m.CreateService(serviceName, path, config, "/managerservice")
	}
	if err != nil {
		return err
	}

	err = startManagerService(service, path)
	closeErr := service.Close()
	if err != nil {
		return err
	}
	return closeErr
}

func UninstallManager() error {
	m, err := serviceManager()
	if err != nil {
		return err
	}
	serviceName := "AmneziaWGManager"
	service, err := m.OpenService(serviceName)
	if err != nil {
		return err
	}
	service.Control(svc.Stop)
	err = service.Delete()
	err2 := service.Close()
	if err != nil {
		return err
	}
	return err2
}

// Service lifecycle operations deliberately have no access to Delete. Only
// explicit uninstall requests may delete a service.
type managedService interface {
	serviceRecovery
	Query() (svc.Status, error)
	Config() (mgr.Config, error)
	UpdateConfig(mgr.Config) error
	Start(...string) error
	Control(svc.Cmd) (svc.Status, error)
	Close() error
}

func startManagerService(service managedService, executablePath string) error {
	status, err := service.Query()
	if err != nil {
		return err
	}
	if status.State == svc.StartPending {
		// Another process (for example the updater) has already started it.
		return nil
	}
	if status.State != svc.Stopped {
		return ErrManagerAlreadyRunning
	}
	config, err := service.Config()
	if err != nil {
		return err
	}
	binaryPath := windows.ComposeCommandLine([]string{executablePath, "/managerservice"})
	if config.BinaryPathName != binaryPath {
		config.BinaryPathName = binaryPath
		if err := service.UpdateConfig(config); err != nil {
			return err
		}
	}
	if err := ensureServiceRecovery(service); err != nil {
		return err
	}
	return service.Start()
}

func startTunnelService(service managedService, executablePath, configPath string) error {
	status, err := service.Query()
	if err != nil {
		return err
	}
	if status.State != svc.Stopped {
		return errors.New("Tunnel already installed and running")
	}
	config, err := service.Config()
	if err != nil {
		return err
	}
	binaryPath := windows.ComposeCommandLine([]string{executablePath, "/tunnelservice", configPath})
	if config.BinaryPathName != binaryPath || config.StartType != mgr.StartAutomatic {
		config.BinaryPathName = binaryPath
		config.StartType = mgr.StartAutomatic
		if err := service.UpdateConfig(config); err != nil {
			return err
		}
	}
	if err := ensureServiceRecovery(service); err != nil {
		return err
	}
	return service.Start()
}

func stopTunnelService(service managedService) error {
	config, err := service.Config()
	if err != nil {
		return err
	}
	actions, err := service.RecoveryActions()
	if err != nil {
		return err
	}
	startType := config.StartType
	if startType == mgr.StartAutomatic {
		startType = mgr.StartManual
	}
	for _, action := range actions {
		if action.Type == mgr.ServiceRestart {
			// SCM can already have a restart queued after an earlier failure.
			// Manual start does not cancel it; disabled prevents it from
			// reactivating a tunnel that the user has explicitly stopped.
			startType = mgr.StartDisabled
			break
		}
	}
	if config.StartType != startType {
		config.StartType = startType
		config.DelayedAutoStart = false
		if err := service.UpdateConfig(config); err != nil {
			return err
		}
	}
	status, err := service.Control(svc.Stop)
	if err == windows.ERROR_SERVICE_NOT_ACTIVE || (err == windows.ERROR_SERVICE_CANNOT_ACCEPT_CTRL && status.State == svc.StopPending) {
		return nil
	}
	return err
}

func InstallTunnel(configPath string) error {
	m, err := serviceManager()
	if err != nil {
		return err
	}
	path, err := os.Executable()
	if err != nil {
		return err
	}

	name, err := conf.NameFromPath(configPath)
	if err != nil {
		return err
	}

	serviceName, err := services.ServiceNameOfTunnel(name)
	if err != nil {
		return err
	}
	service, err := m.OpenService(serviceName)
	if err == windows.ERROR_SERVICE_DOES_NOT_EXIST {
		config := mgr.Config{
			ServiceType:  windows.SERVICE_WIN32_OWN_PROCESS,
			StartType:    mgr.StartAutomatic,
			ErrorControl: mgr.ErrorNormal,
			Dependencies: []string{"Nsi", "TcpIp"},
			DisplayName:  "AmneziaWG Tunnel: " + name,
			SidType:      windows.SERVICE_SID_TYPE_UNRESTRICTED,
		}
		service, err = m.CreateService(serviceName, path, config, "/tunnelservice", configPath)
	}
	if err != nil {
		return err
	}

	err = startTunnelService(service, path, configPath)
	go trackTunnelService(name, service) // Pass off reference to handle.
	return err
}

func StopTunnel(name string) error {
	m, err := serviceManager()
	if err != nil {
		return err
	}
	serviceName, err := services.ServiceNameOfTunnel(name)
	if err != nil {
		return err
	}
	service, err := m.OpenService(serviceName)
	if err != nil {
		return err
	}
	defer service.Close()
	return stopTunnelService(service)
}

func UninstallTunnel(name string) error {
	m, err := serviceManager()
	if err != nil {
		return err
	}
	serviceName, err := services.ServiceNameOfTunnel(name)
	if err != nil {
		return err
	}
	service, err := m.OpenService(serviceName)
	if err != nil {
		return err
	}
	service.Control(svc.Stop)
	err = service.Delete()
	err2 := service.Close()
	if err != nil && err != windows.ERROR_SERVICE_MARKED_FOR_DELETE {
		return err
	}
	return err2
}

func changeTunnelServiceConfigFilePath(name, oldPath, newPath string) {
	var err error
	defer func() {
		if err != nil {
			log.Printf("Unable to change tunnel service command line argument from %#q to %#q: %v", oldPath, newPath, err)
		}
	}()
	m, err := serviceManager()
	if err != nil {
		return
	}
	serviceName, err := services.ServiceNameOfTunnel(name)
	if err != nil {
		return
	}
	service, err := m.OpenService(serviceName)
	if err == windows.ERROR_SERVICE_DOES_NOT_EXIST {
		err = nil
		return
	} else if err != nil {
		return
	}
	defer service.Close()
	config, err := service.Config()
	if err != nil {
		return
	}
	exePath, err := os.Executable()
	if err != nil {
		return
	}
	args, err := windows.DecomposeCommandLine(config.BinaryPathName)
	if err != nil || len(args) != 3 ||
		!strings.EqualFold(args[0], exePath) || args[1] != "/tunnelservice" || !strings.EqualFold(args[2], oldPath) {
		err = nil
		return
	}
	args[2] = newPath
	config.BinaryPathName = windows.ComposeCommandLine(args)
	err = service.UpdateConfig(config)
}

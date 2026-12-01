/* SPDX-License-Identifier: MIT */

package manager

import (
	"errors"
	"reflect"
	"testing"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"
)

func TestStartManagerServicePreservesExistingConfiguration(t *testing.T) {
	for _, startType := range []uint32{mgr.StartAutomatic, mgr.StartManual, mgr.StartDisabled} {
		service := &testTunnelService{
			testServiceRecovery: testServiceRecovery{
				recoveryActions: []mgr.RecoveryAction{{Type: mgr.ServiceRestart, Delay: 42 * time.Second}},
			},
			status: svc.Status{State: svc.Stopped},
			config: mgr.Config{
				StartType:        startType,
				BinaryPathName:   `C:\old\amneziawg.exe /managerservice`,
				DisplayName:      "Custom manager name",
				Description:      "Keep this description",
				Dependencies:     []string{"CustomDependency"},
				ServiceStartName: "LocalSystem",
				DelayedAutoStart: startType == mgr.StartAutomatic,
			},
		}
		want := service.config
		want.BinaryPathName = windows.ComposeCommandLine([]string{`C:\Program Files\AmneziaWG\amneziawg.exe`, "/managerservice"})
		if err := startManagerService(service, `C:\Program Files\AmneziaWG\amneziawg.exe`); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(service.config, want) {
			t.Fatalf("configuration = %#v, want %#v", service.config, want)
		}
		if service.starts != 1 || service.updates != 1 || service.deletes != 0 || service.recoveryUpdates != 0 || service.recoveryFlagUpdates != 0 {
			t.Fatalf("unexpected manager operations: %#v", service)
		}
	}
}

func TestStartManagerServiceHandlesActiveService(t *testing.T) {
	for _, state := range []svc.State{svc.Running, svc.StartPending, svc.StopPending} {
		service := &testTunnelService{status: svc.Status{State: state}}
		err := startManagerService(service, `C:\amneziawg.exe`)
		if state == svc.StartPending {
			if err != nil {
				t.Fatal(err)
			}
		} else if !errors.Is(err, ErrManagerAlreadyRunning) {
			t.Fatalf("error = %v, want %v", err, ErrManagerAlreadyRunning)
		}
		if service.starts != 0 || service.updates != 0 || service.deletes != 0 || service.recoveryUpdates != 0 {
			t.Fatalf("modified active manager: %#v", service)
		}
	}
}

func TestServiceStartPropagatesErrors(t *testing.T) {
	wantErr := windows.ERROR_ACCESS_DENIED
	for _, test := range []struct {
		name  string
		start func(*testTunnelService) error
	}{
		{"manager", func(s *testTunnelService) error { return startManagerService(s, `C:\amneziawg.exe`) }},
		{"tunnel", func(s *testTunnelService) error { return startTunnelService(s, `C:\amneziawg.exe`, `C:\test.conf`) }},
	} {
		t.Run(test.name, func(t *testing.T) {
			for _, operation := range []string{"query", "config", "update", "recovery read", "recovery flag", "recovery actions", "start"} {
				t.Run(operation, func(t *testing.T) {
					service := &testTunnelService{status: svc.Status{State: svc.Stopped}}
					switch operation {
					case "query":
						service.queryErr = wantErr
					case "config":
						service.configErr = wantErr
					case "update":
						service.updateErr = wantErr
					case "recovery read":
						service.recoveryErr = wantErr
					case "recovery flag":
						service.recoveryFlagErr = wantErr
					case "recovery actions":
						service.setRecoveryErr = wantErr
					case "start":
						service.startErr = wantErr
					}
					if err := test.start(service); !errors.Is(err, wantErr) {
						t.Fatalf("error = %v, want %v", err, wantErr)
					}
					if service.deletes != 0 || (operation != "start" && service.starts != 0) {
						t.Fatalf("unexpected lifecycle operations after error: %#v", service)
					}
				})
			}
		})
	}
}

func TestServiceStartConfiguresRecovery(t *testing.T) {
	for _, test := range []struct {
		name  string
		args  []string
		start func(*testTunnelService) error
	}{
		{"manager", []string{`C:\amneziawg.exe`, "/managerservice"}, func(s *testTunnelService) error { return startManagerService(s, `C:\amneziawg.exe`) }},
		{"tunnel", []string{`C:\amneziawg.exe`, "/tunnelservice", `C:\test.conf`}, func(s *testTunnelService) error { return startTunnelService(s, `C:\amneziawg.exe`, `C:\test.conf`) }},
	} {
		t.Run(test.name, func(t *testing.T) {
			service := &testTunnelService{
				status: svc.Status{State: svc.Stopped},
				config: mgr.Config{StartType: mgr.StartAutomatic, BinaryPathName: windows.ComposeCommandLine(test.args)},
			}
			if err := test.start(service); err != nil {
				t.Fatal(err)
			}
			if service.updates != 0 || service.starts != 1 || len(service.recoveryActions) != 4 || !service.recoveryNonCrash {
				t.Fatalf("unexpected service start operations: %#v", service)
			}
		})
	}
}

func TestStopTunnelServicePreventsQueuedRecoveryRestart(t *testing.T) {
	for _, startType := range []uint32{mgr.StartAutomatic, mgr.StartManual, mgr.StartDisabled} {
		service := &testTunnelService{
			testServiceRecovery: testServiceRecovery{
				recoveryActions: []mgr.RecoveryAction{{Type: mgr.ServiceRestart, Delay: time.Minute}},
			},
			status:     svc.Status{State: svc.Stopped},
			config:     mgr.Config{StartType: startType},
			controlErr: windows.ERROR_SERVICE_NOT_ACTIVE,
		}
		if err := stopTunnelService(service); err != nil {
			t.Fatal(err)
		}
		if service.config.StartType != mgr.StartDisabled || service.deletes != 0 || service.recoveryUpdates != 0 {
			t.Fatalf("deactivated tunnel can still be restarted by SCM: %#v", service)
		}
		if err := startTunnelService(service, `C:\amneziawg.exe`, `C:\test.conf`); err != nil {
			t.Fatal(err)
		}
		if service.config.StartType != mgr.StartAutomatic || service.starts != 1 || service.recoveryUpdates != 0 {
			t.Fatalf("could not reactivate the tunnel without changing its policy: %#v", service)
		}
	}
}

func TestStopTunnelServicePropagatesRecoveryQueryError(t *testing.T) {
	service := &testTunnelService{
		testServiceRecovery: testServiceRecovery{recoveryErr: windows.ERROR_ACCESS_DENIED},
		config:              mgr.Config{StartType: mgr.StartAutomatic},
	}
	if err := stopTunnelService(service); !errors.Is(err, windows.ERROR_ACCESS_DENIED) {
		t.Fatalf("error = %v, want access denied", err)
	}
	if len(service.controls) != 0 || service.updates != 0 || service.deletes != 0 {
		t.Fatalf("partially deactivated a tunnel without checking queued recovery: %#v", service)
	}
}

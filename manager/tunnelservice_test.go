/* SPDX-License-Identifier: MIT */

package manager

import (
	"errors"
	"reflect"
	"testing"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"

	"github.com/amnezia-vpn/amneziawg-windows/v3/services"
)

type testTunnelService struct {
	testServiceRecovery
	status     svc.Status
	config     mgr.Config
	queryErr   error
	configErr  error
	updateErr  error
	startErr   error
	controlErr error
	updates    int
	starts     int
	controls   []svc.Cmd
	closes     int
	deletes    int
}

func (s *testTunnelService) Query() (svc.Status, error)  { return s.status, s.queryErr }
func (s *testTunnelService) Config() (mgr.Config, error) { return s.config, s.configErr }
func (s *testTunnelService) UpdateConfig(config mgr.Config) error {
	s.updates++
	if s.updateErr == nil {
		s.config = config
	}
	return s.updateErr
}
func (s *testTunnelService) Start(...string) error {
	s.starts++
	return s.startErr
}
func (s *testTunnelService) Control(cmd svc.Cmd) (svc.Status, error) {
	s.controls = append(s.controls, cmd)
	return s.status, s.controlErr
}
func (s *testTunnelService) Close() error {
	s.closes++
	return nil
}
func (s *testTunnelService) Delete() error {
	s.deletes++
	return nil
}

func TestStartTunnelServiceReusesExistingService(t *testing.T) {
	for _, startType := range []uint32{mgr.StartManual, mgr.StartDisabled, mgr.StartAutomatic} {
		t.Run(map[uint32]string{mgr.StartManual: "manual", mgr.StartDisabled: "disabled", mgr.StartAutomatic: "automatic"}[startType], func(t *testing.T) {
			service := &testTunnelService{
				status: svc.Status{State: svc.Stopped},
				config: mgr.Config{
					StartType:        startType,
					BinaryPathName:   `C:\old\amneziawg.exe /tunnelservice C:\old\test.conf`,
					DisplayName:      "Custom tunnel name",
					Description:      "Keep this description",
					Dependencies:     []string{"Nsi", "TcpIp", "CustomDependency"},
					ServiceStartName: "LocalSystem",
					SidType:          windows.SERVICE_SID_TYPE_UNRESTRICTED,
				},
			}
			want := service.config
			want.StartType = mgr.StartAutomatic
			want.BinaryPathName = windows.ComposeCommandLine([]string{`C:\Program Files\AmneziaWG\amneziawg.exe`, "/tunnelservice", `C:\configs\test.conf.dpapi`})

			err := startTunnelService(service, `C:\Program Files\AmneziaWG\amneziawg.exe`, `C:\configs\test.conf.dpapi`)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(service.config, want) {
				t.Fatalf("service configuration = %#v, want %#v", service.config, want)
			}
			if service.starts != 1 || service.updates != 1 || service.deletes != 0 || len(service.controls) != 0 {
				t.Fatalf("unexpected lifecycle operations: %#v", service)
			}
		})
	}
}

func TestStartTunnelServiceLeavesMatchingConfigAlone(t *testing.T) {
	service := &testTunnelService{
		status: svc.Status{State: svc.Stopped},
		config: mgr.Config{
			StartType:      mgr.StartAutomatic,
			BinaryPathName: windows.ComposeCommandLine([]string{`C:\amneziawg.exe`, "/tunnelservice", `C:\test.conf`}),
		},
	}
	if err := startTunnelService(service, `C:\amneziawg.exe`, `C:\test.conf`); err != nil {
		t.Fatal(err)
	}
	if service.starts != 1 || service.updates != 0 || service.deletes != 0 {
		t.Fatalf("unexpected lifecycle operations: %#v", service)
	}
}

func TestStartTunnelServiceRejectsActiveService(t *testing.T) {
	for _, state := range []svc.State{svc.Running, svc.StartPending, svc.StopPending} {
		service := &testTunnelService{status: svc.Status{State: state}}
		if err := startTunnelService(service, `C:\amneziawg.exe`, `C:\test.conf`); err == nil {
			t.Fatalf("starting a service in state %d succeeded", state)
		}
		if service.starts != 0 || service.updates != 0 || service.deletes != 0 {
			t.Fatalf("modified a service in state %d: %#v", state, service)
		}
	}
}

func TestStartTunnelServicePropagatesErrorsWithoutDeletion(t *testing.T) {
	wantErr := errors.New("service operation failed")
	for _, operation := range []string{"query", "config", "update", "start"} {
		t.Run(operation, func(t *testing.T) {
			service := &testTunnelService{status: svc.Status{State: svc.Stopped}}
			switch operation {
			case "query":
				service.queryErr = wantErr
			case "config":
				service.configErr = wantErr
			case "update":
				service.updateErr = wantErr
			case "start":
				service.startErr = wantErr
			}
			if err := startTunnelService(service, `C:\amneziawg.exe`, `C:\test.conf`); !errors.Is(err, wantErr) {
				t.Fatalf("error = %v, want %v", err, wantErr)
			}
			if service.deletes != 0 || (operation != "start" && service.starts != 0) {
				t.Fatalf("unexpected lifecycle operations after error: %#v", service)
			}
		})
	}
}

func TestStopTunnelServiceRetainsServiceWithoutAutomaticRestart(t *testing.T) {
	for _, startType := range []uint32{mgr.StartAutomatic, mgr.StartManual, mgr.StartDisabled} {
		t.Run(map[uint32]string{mgr.StartAutomatic: "automatic", mgr.StartManual: "manual", mgr.StartDisabled: "disabled"}[startType], func(t *testing.T) {
			service := &testTunnelService{
				status: svc.Status{State: svc.Running},
				config: mgr.Config{
					StartType:        startType,
					BinaryPathName:   `C:\amneziawg.exe /tunnelservice C:\test.conf`,
					Description:      "Keep this description",
					Dependencies:     []string{"Nsi", "TcpIp"},
					DelayedAutoStart: startType == mgr.StartAutomatic,
				},
			}
			want := service.config
			wantUpdates := 0
			if startType == mgr.StartAutomatic {
				want.StartType = mgr.StartManual
				want.DelayedAutoStart = false
				wantUpdates = 1
			}
			if err := stopTunnelService(service); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(service.config, want) {
				t.Fatalf("service configuration = %#v, want %#v", service.config, want)
			}
			if !reflect.DeepEqual(service.controls, []svc.Cmd{svc.Stop}) || service.updates != wantUpdates || service.deletes != 0 {
				t.Fatalf("unexpected lifecycle operations: %#v", service)
			}
		})
	}
}

func TestStopTunnelServiceHandlesRepeatedStops(t *testing.T) {
	for _, test := range []struct {
		name  string
		state svc.State
		err   error
	}{
		{"stopped", svc.Stopped, windows.ERROR_SERVICE_NOT_ACTIVE},
		{"stopping", svc.StopPending, windows.ERROR_SERVICE_CANNOT_ACCEPT_CTRL},
	} {
		t.Run(test.name, func(t *testing.T) {
			service := &testTunnelService{
				status:     svc.Status{State: test.state},
				config:     mgr.Config{StartType: mgr.StartManual},
				controlErr: test.err,
			}
			if err := stopTunnelService(service); err != nil {
				t.Fatal(err)
			}
			if service.deletes != 0 {
				t.Fatal("stopping deleted the service")
			}
		})
	}
}

func TestStopTunnelServicePropagatesErrorsWithoutDeletion(t *testing.T) {
	wantErr := windows.ERROR_ACCESS_DENIED
	for _, operation := range []string{"config", "update", "control"} {
		t.Run(operation, func(t *testing.T) {
			service := &testTunnelService{config: mgr.Config{StartType: mgr.StartAutomatic}}
			switch operation {
			case "config":
				service.configErr = wantErr
			case "update":
				service.updateErr = wantErr
			case "control":
				service.controlErr = wantErr
			}
			if err := stopTunnelService(service); !errors.Is(err, wantErr) {
				t.Fatalf("error = %v, want %v", err, wantErr)
			}
			if service.deletes != 0 || (operation != "control" && len(service.controls) != 0) {
				t.Fatalf("unexpected lifecycle operations after error: %#v", service)
			}
		})
	}
}

func TestMonitorTunnelServiceRetainsStoppedServicesAndTracksRestarts(t *testing.T) {
	for _, test := range []struct {
		name      string
		startType uint32
		status    svc.Status
		queryErr  error
	}{
		{name: "stopped"},
		{name: "never started", status: svc.Status{Win32ExitCode: uint32(windows.ERROR_SERVICE_NEVER_STARTED)}},
		{name: "disabled", startType: mgr.StartDisabled},
		{name: "win32 error", status: svc.Status{Win32ExitCode: uint32(windows.ERROR_ACCESS_DENIED)}},
		{name: "service error", status: svc.Status{Win32ExitCode: uint32(windows.ERROR_SERVICE_SPECIFIC_ERROR), ServiceSpecificExitCode: uint32(services.ErrorLoadConfiguration)}},
		{name: "query error", queryErr: windows.ERROR_ACCESS_DENIED},
	} {
		t.Run(test.name, func(t *testing.T) {
			service := &testTunnelService{config: mgr.Config{StartType: test.startType}, status: test.status, queryErr: test.queryErr}
			service.status.State = svc.Stopped
			name := t.Name()
			monitorTunnelService(name, service, func(callback func(uint32) bool) error {
				timeoutState := TunnelStopped
				if service.queryErr != nil {
					timeoutState = TunnelUnknown
				}
				for _, event := range []struct {
					notification uint32
					want         TunnelState
				}{
					{windows.SERVICE_NOTIFY_STOPPED, TunnelStopped},
					{0, timeoutState},
					{windows.SERVICE_NOTIFY_START_PENDING, TunnelStarting},
					{windows.SERVICE_NOTIFY_RUNNING, TunnelStarted},
					{windows.SERVICE_NOTIFY_STOP_PENDING, TunnelStopping},
					{windows.SERVICE_NOTIFY_STOPPED, TunnelStopped},
				} {
					if callback(event.notification) {
						t.Fatalf("tracker ended on notification %#x", event.notification)
					}
					trackedTunnelsLock.Lock()
					state := trackedTunnels[name]
					trackedTunnelsLock.Unlock()
					if state != event.want {
						t.Fatalf("tracked state = %v, want %v", state, event.want)
					}
				}
				if !callback(windows.SERVICE_NOTIFY_DELETE_PENDING) {
					t.Fatal("tracker did not release a service marked for deletion")
				}
				return nil
			})
			assertTunnelTrackerReleased(t, name, service)
		})
	}
}

func TestMonitorTunnelServiceReleasesExplicitlyDeletedService(t *testing.T) {
	for _, test := range []struct {
		name         string
		beforeTrack  bool
		notification uint32
	}{
		{name: "already marked", beforeTrack: true},
		{name: "marked during monitoring"},
		{name: "deleted notification", notification: windows.SERVICE_NOTIFY_DELETED},
	} {
		t.Run(test.name, func(t *testing.T) {
			service := &testTunnelService{status: svc.Status{State: svc.Stopped}}
			if test.beforeTrack {
				service.configErr = windows.ERROR_SERVICE_MARKED_FOR_DELETE
			}
			name := t.Name()
			monitorTunnelService(name, service, func(callback func(uint32) bool) error {
				if test.beforeTrack {
					t.Fatal("subscribed to a service already marked for deletion")
				}
				if test.notification == 0 {
					service.configErr = windows.ERROR_SERVICE_MARKED_FOR_DELETE
				}
				if !callback(test.notification) {
					t.Fatal("tracker did not finish after explicit deletion")
				}
				return nil
			})
			assertTunnelTrackerReleased(t, name, service)
		})
	}
}

func assertTunnelTrackerReleased(t *testing.T, name string, service *testTunnelService) {
	t.Helper()
	if service.closes != 1 || service.deletes != 0 || len(service.controls) != 0 {
		t.Errorf("unexpected tracker lifecycle operations: %#v", service)
	}
	trackedTunnelsLock.Lock()
	_, found := trackedTunnels[name]
	trackedTunnelsLock.Unlock()
	if found {
		t.Error("finished tracker left a stale entry")
	}
}

/* SPDX-License-Identifier: MIT */

package manager

import (
	"errors"
	"reflect"
	"testing"
	"time"

	"golang.org/x/sys/windows/svc/mgr"
)

type testServiceRecovery struct {
	recoveryActions     []mgr.RecoveryAction
	recoveryErr         error
	setRecoveryErr      error
	recoveryFlagErr     error
	recoveryUpdates     int
	recoveryFlagUpdates int
	recoveryResetPeriod uint32
	recoveryNonCrash    bool
}

func (s *testServiceRecovery) RecoveryActions() ([]mgr.RecoveryAction, error) {
	return s.recoveryActions, s.recoveryErr
}
func (s *testServiceRecovery) SetRecoveryActions(actions []mgr.RecoveryAction, resetPeriod uint32) error {
	s.recoveryUpdates++
	if s.setRecoveryErr == nil {
		s.recoveryActions = append([]mgr.RecoveryAction(nil), actions...)
		s.recoveryResetPeriod = resetPeriod
	}
	return s.setRecoveryErr
}
func (s *testServiceRecovery) SetRecoveryActionsOnNonCrashFailures(flag bool) error {
	s.recoveryFlagUpdates++
	if s.recoveryFlagErr == nil {
		s.recoveryNonCrash = flag
	}
	return s.recoveryFlagErr
}

func TestEnsureServiceRecoveryInstallsBoundedPolicy(t *testing.T) {
	service := &testServiceRecovery{}
	if err := ensureServiceRecovery(service); err != nil {
		t.Fatal(err)
	}
	want := []mgr.RecoveryAction{
		{Type: mgr.ServiceRestart, Delay: 5 * time.Second},
		{Type: mgr.ServiceRestart, Delay: 15 * time.Second},
		{Type: mgr.ServiceRestart, Delay: time.Minute},
		{Type: mgr.NoAction},
	}
	if !reflect.DeepEqual(service.recoveryActions, want) || service.recoveryResetPeriod != 86400 || !service.recoveryNonCrash {
		t.Fatalf("incorrect recovery policy: %#v", service)
	}
	if err := ensureServiceRecovery(service); err != nil {
		t.Fatal(err)
	}
	if service.recoveryUpdates != 1 || service.recoveryFlagUpdates != 1 {
		t.Fatalf("reinstalled an existing recovery policy: %#v", service)
	}
}

func TestEnsureServiceRecoveryPreservesAdministratorPolicy(t *testing.T) {
	for _, action := range []int{mgr.NoAction, mgr.ServiceRestart, mgr.RunCommand} {
		service := &testServiceRecovery{
			recoveryActions:     []mgr.RecoveryAction{{Type: action, Delay: 42 * time.Second}},
			recoveryResetPeriod: 1234,
		}
		if err := ensureServiceRecovery(service); err != nil {
			t.Fatal(err)
		}
		if service.recoveryUpdates != 0 || service.recoveryFlagUpdates != 0 || service.recoveryNonCrash || service.recoveryResetPeriod != 1234 {
			t.Fatalf("changed an administrator-defined recovery policy: %#v", service)
		}
	}
}

func TestEnsureServiceRecoveryPropagatesErrors(t *testing.T) {
	wantErr := errors.New("recovery operation failed")
	for _, operation := range []string{"read", "flag", "actions"} {
		t.Run(operation, func(t *testing.T) {
			service := &testServiceRecovery{}
			switch operation {
			case "read":
				service.recoveryErr = wantErr
			case "flag":
				service.recoveryFlagErr = wantErr
			case "actions":
				service.setRecoveryErr = wantErr
			}
			if err := ensureServiceRecovery(service); !errors.Is(err, wantErr) {
				t.Fatalf("error = %v, want %v", err, wantErr)
			}
			if len(service.recoveryActions) != 0 {
				t.Fatalf("installed recovery actions after a failure: %#v", service)
			}
			service.recoveryErr, service.recoveryFlagErr, service.setRecoveryErr = nil, nil, nil
			if err := ensureServiceRecovery(service); err != nil {
				t.Fatalf("could not retry recovery configuration: %v", err)
			}
			if !service.recoveryNonCrash || len(service.recoveryActions) != 4 {
				t.Fatalf("incomplete policy after retry: %#v", service)
			}
		})
	}
}

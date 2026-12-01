/* SPDX-License-Identifier: MIT */

package manager

import (
	"fmt"
	"time"

	"golang.org/x/sys/windows/svc/mgr"
)

type serviceRecovery interface {
	RecoveryActions() ([]mgr.RecoveryAction, error)
	SetRecoveryActions([]mgr.RecoveryAction, uint32) error
	SetRecoveryActionsOnNonCrashFailures(bool) error
}

func ensureServiceRecovery(service serviceRecovery) error {
	actions, err := service.RecoveryActions()
	if err != nil {
		return fmt.Errorf("Unable to read service recovery actions: %w", err)
	}
	if len(actions) != 0 {
		// Preserve administrator-defined policies, including an explicit
		// NoAction policy and its non-crash failure flag.
		return nil
	}
	// SCM repeats the last action indefinitely. End with NoAction so a
	// persistent configuration error cannot cause an endless restart loop.
	actions = []mgr.RecoveryAction{
		{Type: mgr.ServiceRestart, Delay: 5 * time.Second},
		{Type: mgr.ServiceRestart, Delay: 15 * time.Second},
		{Type: mgr.ServiceRestart, Delay: time.Minute},
		{Type: mgr.NoAction},
	}
	if err := service.SetRecoveryActionsOnNonCrashFailures(true); err != nil {
		return fmt.Errorf("Unable to enable recovery for service errors: %w", err)
	}
	if err := service.SetRecoveryActions(actions, 24*60*60); err != nil {
		return fmt.Errorf("Unable to set service recovery actions: %w", err)
	}
	return nil
}

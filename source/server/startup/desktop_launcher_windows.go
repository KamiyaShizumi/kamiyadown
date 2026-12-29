//go:build windows

// SPDX-License-Identifier: AGPL-3.0-only
package startup

// Desktop launches retain their explicit profile but let the native owner select
// a fresh loopback port. Service/CLI registrations keep their existing behavior.
func commandForDesktop(executable, launcher string, opts LaunchOptions) (string, error) {
	if launcher != "" {
		executable = launcher
		opts.Headless = false
		opts.Port = 0
	}
	return commandForWithOptions(executable, opts)
}

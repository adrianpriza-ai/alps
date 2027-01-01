package more

import (
	"context"
	"fmt"
	"os"
	"strings"

	"github.com/adrianpriza-ai/alps/platform"
	"github.com/adrianpriza-ai/alps/runner"
)

// cleanupOwnedItems removes tracked items with proper privilege handling.
// Uses sudo on non-Termux systems unless already root.
func cleanupOwnedItems(items []OwnedItem) error {
	if len(items) == 0 {
		return nil
	}

	style := currentStyle()
	symOK := style.SymOK
	symWarn := style.SymWarn

	fmt.Printf("  cleaning up owned items (%d items)...\n", len(items))

	// Check if we need sudo
	needSudo := !platform.IsTermux() && !platform.IsMacOS() && !platform.IsRoot()
	failed := 0

	for i := len(items) - 1; i >= 0; i-- {
		item := items[i]

		switch item.Type {
		case "file":
			if err := removePathWithSudo(item.Path, needSudo); err != nil {
				fmt.Printf("  %s  failed to remove file %s: %v\n", symWarn, item.Path, err)
				failed++
			} else {
				fmt.Printf("  %s  removed file %s\n", symOK, item.Path)
			}
		case "dir":
			if err := removeDir(item.Path); err != nil {
				fmt.Printf("  %s  failed to remove directory %s: %v\n", symWarn, item.Path, err)
				failed++
			} else {
				fmt.Printf("  %s  removed directory %s\n", symOK, item.Path)
			}
		case "symlink":
			if err := removePathWithSudo(item.Path, needSudo); err != nil {
				fmt.Printf("  %s  failed to remove symlink %s: %v\n", symWarn, item.Path, err)
				failed++
			} else {
				fmt.Printf("  %s  removed symlink %s\n", symOK, item.Path)
			}
		case "service":
			if err := removeService(item.Path); err != nil {
				fmt.Printf("  %s  failed to remove service %s: %v\n", symWarn, item.Path, err)
				failed++
			} else {
				fmt.Printf("  %s  removed service %s\n", symOK, item.Path)
			}
		}
	}
	if failed > 0 {
		return fmt.Errorf("%d owned item(s) could not be removed", failed)
	}
	return nil
}

// removePathWithSudo removes a file or symlink with optional sudo privilege escalation.
// Used by cleanupOwnedItems() for both file and symlink removal. Values replayed
// from installed.json are exec arguments, but a flag-shaped value from a stale
// or tampered state file must still never become an rm/rmdir option.
func removePathWithSudo(path string, useSudo bool) error {
	if strings.HasPrefix(path, "-") {
		return fmt.Errorf("refusing to remove flag-shaped path %q", path)
	}
	r := runner.NewDefaultRunner(false)
	cmd := runner.BuildCommand("rm", "-f", path)
	if useSudo && !(platform.IsTermux() || platform.IsMacOS()) {
		cmd = cmd.WithPrivilege()
	}
	return r.Run(context.Background(), cmd)
}

// removeDir removes a directory using rmdir (only works on empty dirs).
// Uses the runner package for consistent privilege escalation on systems
// where the directory may require elevated permissions to remove.
func removeDir(path string) error {
	if strings.HasPrefix(path, "-") {
		return fmt.Errorf("refusing to remove flag-shaped path %q", path)
	}
	// A missing directory is already gone; retrying cleanup must not keep
	// failing forever on an item that was removed earlier.
	if _, err := os.Stat(path); os.IsNotExist(err) {
		return nil
	}
	r := runner.NewDefaultRunner(false)
	cmd := runner.BuildCommand("rmdir", path).WithPrivilege()
	if err := r.Run(context.Background(), cmd); err != nil {
		fmt.Fprintf(os.Stderr, "  warning: could not remove directory %s (not empty?): %v\n", path, err)
		return err
	}
	return nil
}

// removeService stops, disables, and removes a systemd service file.
func removeService(service string) error {
	if platform.IsTermux() || platform.IsMacOS() {
		return nil
	}
	// The name is replayed from installed.json; a dash-prefixed value would
	// be parsed as a systemctl option (e.g. --root=) rather than a unit.
	if strings.HasPrefix(service, "-") {
		return fmt.Errorf("refusing to manage flag-shaped service name %q", service)
	}

	r := runner.NewDefaultRunner(false)

	// Stop the service
	stopCmd := runner.BuildCommand("systemctl", "stop", service).WithPrivilege()
	_ = r.Run(context.Background(), stopCmd)

	// Disable the service
	disableCmd := runner.BuildCommand("systemctl", "disable", service).WithPrivilege()
	_ = r.Run(context.Background(), disableCmd)

	// Remove the service file
	serviceFile := "/etc/systemd/system/" + service
	if _, err := os.Stat(serviceFile); err == nil {
		if err := removePathWithSudo(serviceFile, true); err != nil {
			return err
		}
	}

	return nil
}

// cleanupTempFiles removes the per-run scratch directory holding the
// execution manifest and its temp scripts. Only this run's directory is
// touched, so a concurrent alps run's manifest/scripts are never clobbered.
func cleanupTempFiles() {
	if runScratchDir == "" {
		return
	}
	_ = os.RemoveAll(runScratchDir)
	runScratchDir = ""
}

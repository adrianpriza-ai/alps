package pkgregistry

import (
	"slices"
	"testing"
)

func TestParseOperandsRejectsFlagShapedOperand(t *testing.T) {
	pkgs, flags, err := ParseOperands([]string{"foo", "--hookdir=/x", "-y"})
	if err == nil {
		t.Fatal("ParseOperands() accepted a dash-prefixed operand, want error")
	}

	wantMsg := `invalid operand "--hookdir=/x": package names must not start with '-'`
	if err.Error() != wantMsg {
		t.Errorf("ParseOperands() error = %q, want %q", err.Error(), wantMsg)
	}
	if pkgs != nil {
		t.Errorf("ParseOperands() pkgs on error = %v, want nil", pkgs)
	}
	// The alps meta-flags preceding the bad operand are still reported so the
	// caller can honour them when printing its own error.
	if !flags.NoConfirm {
		t.Errorf("ParseOperands() flags.NoConfirm on error = false, want true")
	}
}

func TestParseOperandsAcceptsCleanOperands(t *testing.T) {
	pkgs, flags, err := ParseOperands([]string{"curl", "wget", "-y", "--dry-run"})
	if err != nil {
		t.Fatalf("ParseOperands() unexpected error: %v", err)
	}

	want := []string{"curl", "wget"}
	if !slices.Equal(pkgs, want) {
		t.Errorf("ParseOperands() pkgs = %v, want %v", pkgs, want)
	}
	if !flags.NoConfirm || !flags.DryRun {
		t.Errorf("ParseOperands() flags = %+v, want NoConfirm and DryRun set", flags)
	}
}

func TestParseFlagsExtKeepsDashPrefixedArgs(t *testing.T) {
	// ParseFlagsExt stays permissive on purpose: the generic pass-through
	// forwards dash-prefixed args pinned behind a "--" separator. Only the
	// operand paths (ParseOperands) reject them.
	pkgs, _ := ParseFlagsExt([]string{"foo", "--hookdir=/x"})
	want := []string{"foo", "--hookdir=/x"}
	if !slices.Equal(pkgs, want) {
		t.Errorf("ParseFlagsExt() pkgs = %v, want %v", pkgs, want)
	}
}

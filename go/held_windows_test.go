package cas

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/openabstractions/abstraction-identity/fileid"
	"github.com/openabstractions/abstraction-identity/go/privatedir"
	"golang.org/x/sys/windows"
)

// setDACL gives path a protected DACL: this account, SYSTEM and
// Administrators with inherited full control, then extra.
func setDACL(t *testing.T, path, extra string) {
	t.Helper()
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	u := user.User.Sid.String()
	sd, err := windows.SecurityDescriptorFromString("D:P(A;OICI;FA;;;" + u + ")(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)" + extra)
	if err != nil {
		t.Fatal(err)
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		t.Fatal(err)
	}
	if err := windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, dacl, nil); err != nil {
		t.Fatal(err)
	}
}

// CAS-WIN-ENTRY: a held folder other accounts may change refuses only the
// replace of a present record; creates, removals and reads stay; a leaf
// outside the namespace rule and a reparse point at the lock are refused.
func TestHeldWindowsReplaceNeedsOwnNamespace(t *testing.T) {
	ctx := context.Background()

	t.Run("own folder replaces", func(t *testing.T) {
		dir := privateFolder(t)
		parent := holdFolder(t, dir)
		if err := privatedir.CheckOwnNamespace(parent); err != nil {
			t.Fatalf("a folder private to this account: %v", err)
		}
		for _, v := range []string{"1", "2"} {
			if err := ChangeLimitAt(ctx, parent, "record", 16, setValue(v)); err != nil {
				t.Fatal(err)
			}
		}
		if got, _ := os.ReadFile(filepath.Join(dir, "record")); string(got) != "2" {
			t.Fatalf("record = %q", got)
		}
	})

	t.Run("shared folder", func(t *testing.T) {
		dir := t.TempDir()
		record := filepath.Join(dir, "record")
		if err := os.WriteFile(record, []byte("old"), 0o600); err != nil {
			t.Fatal(err)
		}
		setDACL(t, dir, "(A;;0x2;;;WD)") // Everyone FILE_ADD_FILE on the folder alone
		parent := holdFolder(t, dir)
		if err := ChangeLimitAt(ctx, parent, "record", 16, setValue("new")); !errors.Is(err, errors.ErrUnsupported) {
			t.Fatalf("replace in a shared folder: %v, want errors.ErrUnsupported", err)
		}
		if got, _ := os.ReadFile(record); string(got) != "old" {
			t.Fatalf("refused replace changed the record to %q", got)
		}
		if got, err := ReadLimitAt(ctx, parent, "record", 16); string(got) != "old" || err != nil {
			t.Fatalf("read = %q, %v", got, err)
		}
		if err := ChangeLimitAt(ctx, parent, "fresh", 16, setValue("1")); err != nil {
			t.Fatalf("absent-base create: %v", err)
		}
		afterStage = func(string) { os.WriteFile(filepath.Join(dir, "raced"), []byte("theirs"), 0o600) }
		err := ChangeLimitAt(ctx, parent, "raced", 16, setValue("mine"))
		afterStage = nil
		if !errors.Is(err, ErrMoved) {
			t.Fatalf("create meeting a new name: %v, want ErrMoved", err)
		}
		if got, _ := os.ReadFile(filepath.Join(dir, "raced")); string(got) != "theirs" {
			t.Fatalf("the name that appeared holds %q", got)
		}
		if err := ChangeLimitAt(ctx, parent, "record", 16, func([]byte) ([]byte, error) { return nil, Delete }); err != nil {
			t.Fatalf("remove of the pinned record: %v", err)
		}
		if _, err := os.Stat(record); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("record after removal: %v", err)
		}
	})

	t.Run("namespace predicate", func(t *testing.T) {
		cases := []struct {
			name, ace string
			admit     bool
		}{
			{"inherit-only Users DELETE", "(A;OICIIO;SD;;;BU)", false},
			{"Authenticated Users read", "(A;;FR;;;AU)", true},
			{"Everyone add file", "(A;;0x2;;;WD)", false},
			{"Everyone denied", "(D;;FA;;;WD)", true},
		}
		for _, c := range cases {
			dir := t.TempDir()
			setDACL(t, dir, c.ace)
			err := privatedir.CheckOwnNamespace(holdFolder(t, dir))
			if c.admit != (err == nil) || (err != nil && !errors.Is(err, errors.ErrUnsupported)) {
				t.Errorf("%s: %v, want admitted %v", c.name, err, c.admit)
			}
		}
	})

	t.Run("record open to others", func(t *testing.T) {
		dir := t.TempDir()
		record := filepath.Join(dir, "record")
		if err := os.WriteFile(record, []byte("old"), 0o600); err != nil {
			t.Fatal(err)
		}
		setDACL(t, record, "(A;;SD;;;AU)") // Authenticated Users DELETE on the record
		parent := holdFolder(t, dir)
		if got, err := ReadLimitAt(ctx, parent, "record", 16); got != nil || !errors.Is(err, errors.ErrUnsupported) {
			t.Fatalf("read = %q, %v, want errors.ErrUnsupported", got, err)
		}
		if err := ChangeLimitAt(ctx, parent, "record", 16, setValue("new")); !errors.Is(err, errors.ErrUnsupported) {
			t.Fatalf("change: %v, want errors.ErrUnsupported", err)
		}
	})

	t.Run("reparse point at the lock", func(t *testing.T) {
		dir, target := t.TempDir(), t.TempDir()
		link := filepath.Join(dir, "record.lock")
		if out, err := exec.Command("cmd", "/c", "mklink", "/J", link, target).CombinedOutput(); err != nil {
			t.Fatalf("mklink /J: %v: %s", err, out)
		}
		t.Cleanup(func() { os.Remove(link) })
		if err := ChangeLimitAt(ctx, holdFolder(t, dir), "record", 16, setValue("1")); !errors.Is(err, fileid.ErrLink) {
			t.Fatalf("junction at the lock: %v, want fileid.ErrLink", err)
		}
		if entries, _ := os.ReadDir(target); len(entries) != 0 {
			t.Fatalf("the junction's target holds %v", entries)
		}
		if _, err := os.Stat(filepath.Join(dir, "record")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("record after refusal: %v", err)
		}
	})
}

//go:build darwin || linux

package cas

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/openabstractions/abstraction-identity/fileid"
)

func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// CAS-POSIX-ENTRY: a held change checks the record's entry by inode right
// before the final rename, never follows a link, and creates an absent
// record exclusively.
func TestHeldChangeLooksAtTheEntryLast(t *testing.T) {
	ctx := context.Background()
	setup := func(t *testing.T) (string, fileid.Handle) {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "record"), []byte("old"), 0o600); err != nil {
			t.Fatal(err)
		}
		return dir, holdFolder(t, dir)
	}

	t.Run("symbolic link before the last look", func(t *testing.T) {
		dir, parent := setup(t)
		target := filepath.Join(t.TempDir(), "target")
		if err := os.WriteFile(target, []byte("theirs"), 0o640); err != nil {
			t.Fatal(err)
		}
		afterStage = func(string) {
			record := filepath.Join(dir, "record")
			os.Remove(record)
			os.Symlink(target, record)
		}
		defer func() { afterStage = nil }()
		if err := ChangeLimitAt(ctx, parent, "record", 16, setValue("new")); !errors.Is(err, fileid.ErrLink) {
			t.Fatalf("link at the record: %v, want fileid.ErrLink", err)
		}
		info, err := os.Stat(target)
		if err != nil || info.Mode().Perm() != 0o640 || readFile(t, target) != "theirs" {
			t.Fatalf("the link's target changed: %v %v", info, err)
		}
		if l, err := os.Lstat(filepath.Join(dir, "record")); err != nil || l.Mode()&os.ModeSymlink == 0 {
			t.Fatalf("the link did not stay: %v %v", l, err)
		}
	})

	t.Run("other file before the last look", func(t *testing.T) {
		dir, parent := setup(t)
		afterStage = func(string) {
			record := filepath.Join(dir, "record")
			os.Remove(record)
			os.WriteFile(record, []byte("swapped"), 0o600)
		}
		defer func() { afterStage = nil }()
		if err := ChangeLimitAt(ctx, parent, "record", 16, setValue("new")); !errors.Is(err, ErrMoved) {
			t.Fatalf("swapped record: %v, want ErrMoved", err)
		}
		if got := readFile(t, filepath.Join(dir, "record")); got != "swapped" {
			t.Fatalf("the swapped file holds %q", got)
		}
	})

	t.Run("absent record created meanwhile", func(t *testing.T) {
		dir := t.TempDir()
		parent := holdFolder(t, dir)
		afterStage = func(string) { os.WriteFile(filepath.Join(dir, "record"), []byte("theirs"), 0o600) }
		defer func() { afterStage = nil }()
		if err := ChangeLimitAt(ctx, parent, "record", 16, setValue("mine")); !errors.Is(err, ErrMoved) {
			t.Fatalf("create meeting a new file: %v, want ErrMoved", err)
		}
		if got := readFile(t, filepath.Join(dir, "record")); got != "theirs" {
			t.Fatalf("the created file holds %q", got)
		}
	})

	t.Run("exchange swapped back", func(t *testing.T) {
		if runtime.GOOS != "linux" {
			t.Skip("RENAME_EXCHANGE is Linux's")
		}
		dir, parent := setup(t)
		betweenLastLookAndRename = func(path string) {
			os.Remove(path)
			os.WriteFile(path, []byte("swapped"), 0o600)
		}
		defer func() { betweenLastLookAndRename = nil }()
		if err := ChangeLimitAt(ctx, parent, "record", 16, setValue("new")); !errors.Is(err, ErrMoved) {
			t.Fatalf("entry swapped after the last look: %v, want ErrMoved", err)
		}
		if got := readFile(t, filepath.Join(dir, "record")); got != "swapped" {
			t.Fatalf("the swapped entry was not exchanged back: %q", got)
		}
		if entries, _ := os.ReadDir(dir); len(entries) != 2 {
			t.Fatalf("left %v", entries)
		}
	})

	t.Run("group-writable folder without the sticky bit", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.Chmod(dir, 0o770); err != nil {
			t.Fatal(err)
		}
		if err := ChangeLimitAt(ctx, holdFolder(t, dir), "record", 16, setValue("1")); !errors.Is(err, errors.ErrUnsupported) {
			t.Fatalf("unshared-parent rule: %v, want errors.ErrUnsupported", err)
		}
	})
}

// CAS-STICKY-LEAF: in every held folder an existing lock or record owned by
// neither this process's user nor root is refused and left alone.
func TestHeldRefusesForeignLeaves(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("giving a leaf to another account needs root")
	}
	const other = 4242
	ctx := context.Background()
	sticky := func(t *testing.T) string {
		dir := filepath.Join(t.TempDir(), "shared")
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(dir, os.ModeSticky|0o777); err != nil {
			t.Fatal(err)
		}
		return dir
	}
	foreign := func(t *testing.T, path, data string) {
		if err := os.WriteFile(path, []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chown(path, other, other); err != nil {
			t.Fatal(err)
		}
	}

	t.Run("foreign lock", func(t *testing.T) {
		dir := sticky(t)
		foreign(t, filepath.Join(dir, "record.lock"), "")
		err := ChangeLimitAt(ctx, holdFolder(t, dir), "record", 16, setValue("1"))
		if !errors.Is(err, errors.ErrUnsupported) || !strings.Contains(err.Error(), "uid 4242") {
			t.Fatalf("foreign lock: %v, want errors.ErrUnsupported naming uid 4242", err)
		}
		if _, err := os.Stat(filepath.Join(dir, "record")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("record after refusal: %v", err)
		}
	})

	t.Run("foreign record", func(t *testing.T) {
		dir := sticky(t)
		foreign(t, filepath.Join(dir, "record"), "theirs")
		parent := holdFolder(t, dir)
		if got, err := ReadLimitAt(ctx, parent, "record", 16); got != nil || !errors.Is(err, errors.ErrUnsupported) || !strings.Contains(err.Error(), "uid 4242") {
			t.Fatalf("read of a foreign record = %q, %v", got, err)
		}
		edited := false
		err := ChangeLimitAt(ctx, parent, "record", 16, func(b []byte) ([]byte, error) { edited = true; return b, nil })
		if !errors.Is(err, errors.ErrUnsupported) || edited {
			t.Fatalf("change of a foreign record: %v (edit saw it: %v)", err, edited)
		}
		if readFile(t, filepath.Join(dir, "record")) != "theirs" {
			t.Fatal("the foreign record changed")
		}
	})

	t.Run("foreign record created before the rename", func(t *testing.T) {
		dir := sticky(t)
		afterStage = func(string) { foreign(t, filepath.Join(dir, "record"), "theirs") }
		defer func() { afterStage = nil }()
		if err := ChangeLimitAt(ctx, holdFolder(t, dir), "record", 16, setValue("mine")); !errors.Is(err, ErrMoved) {
			t.Fatalf("exclusive create: %v, want ErrMoved", err)
		}
		if readFile(t, filepath.Join(dir, "record")) != "theirs" {
			t.Fatal("the foreign record changed")
		}
	})

	t.Run("own and root leaves", func(t *testing.T) {
		dir := sticky(t)
		parent := holdFolder(t, dir)
		for _, v := range []string{"1", "2"} {
			if err := ChangeLimitAt(ctx, parent, "record", 16, setValue(v)); err != nil {
				t.Fatal(err)
			}
		}
	})

	t.Run("foreign leaf in an unshared folder", func(t *testing.T) {
		dir := t.TempDir()
		foreign(t, filepath.Join(dir, "record"), "theirs")
		if _, err := ReadLimitAt(ctx, holdFolder(t, dir), "record", 16); !errors.Is(err, errors.ErrUnsupported) || !strings.Contains(err.Error(), "uid 4242") {
			t.Fatalf("foreign leaf after a chown: %v, want errors.ErrUnsupported", err)
		}
	})
}

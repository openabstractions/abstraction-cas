package cas

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestRemoveComparesPresenceAndBytes(t *testing.T) {
	path := filepath.Join(t.TempDir(), "record")
	if err := Remove(path, nil); err != nil {
		t.Fatal(err)
	}
	if err := Remove(path, []byte{}); !errors.Is(err, ErrMoved) {
		t.Fatalf("present empty base for an absent value: %v", err)
	}
	if err := Write(path, nil, []byte{}); err != nil {
		t.Fatal(err)
	}
	if err := Remove(path, nil); !errors.Is(err, ErrMoved) {
		t.Fatalf("absent base for a present empty value: %v", err)
	}
	if err := Remove(path, []byte("old")); !errors.Is(err, ErrMoved) {
		t.Fatalf("stale base for a present empty value: %v", err)
	}
	if data, err := Read(path); err != nil || data == nil || len(data) != 0 {
		t.Fatalf("refused removal left %q, %v", data, err)
	}
	if err := Remove(path, []byte{}); err != nil {
		t.Fatal(err)
	}
	if data, err := Read(path); err != nil || data != nil {
		t.Fatalf("removed value reads %q, %v", data, err)
	}
	if err := Remove(path, []byte{}); !errors.Is(err, ErrMoved) {
		t.Fatalf("a removal must compare again after the value disappears: %v", err)
	}
	if err := Write(path, nil, []byte("recreated")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path + ".lock"); err != nil {
		t.Fatal("the CAS lock must remain named", err)
	}
}

func TestRemoveDoesNotLoseConcurrentChange(t *testing.T) {
	ctx := t.Context()
	if deadline, ok := t.Deadline(); ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithDeadline(ctx, deadline)
		defer cancel()
	}
	path := filepath.Join(t.TempDir(), "record")
	base := []byte("initial")
	if err := Write(path, nil, base); err != nil {
		t.Fatal(err)
	}
	entered, allowChange := make(chan struct{}), make(chan struct{})
	changed := make(chan error, 1)
	go func() {
		changed <- Change(path, func([]byte) ([]byte, error) {
			close(entered)
			select {
			case <-allowChange:
				return []byte("successor"), nil
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		})
	}()
	select {
	case <-entered:
	case err := <-changed:
		t.Fatal("Change did not acquire the native lock", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	pl, err := beside(path)
	if err != nil {
		t.Fatal(err)
	}
	probe, err := os.OpenFile(pl.lock, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	acquired, err := tryFlock(probe)
	if err = errors.Join(err, probe.Close()); err != nil || acquired {
		t.Fatalf("Change did not hold the native lock for this data name: acquired=%t, %v", acquired, err)
	}
	started, removed := make(chan struct{}), make(chan error, 1)
	go func() {
		close(started)
		removed <- Remove(path, base)
	}()
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	close(allowChange)
	select {
	case err := <-changed:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	select {
	case err := <-removed:
		if !errors.Is(err, ErrMoved) {
			t.Fatalf("concurrent removal should refuse the previous base: %v", err)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if data, err := Read(path); err != nil || string(data) != "successor" {
		t.Fatalf("concurrent writer left %q, %v", data, err)
	}
}

func TestChangeDeleteIsAnExplicitEdit(t *testing.T) {
	path := filepath.Join(t.TempDir(), "record")
	write := func() {
		t.Helper()
		if err := Write(path, nil, []byte("initial")); err != nil {
			t.Fatal(err)
		}
	}
	deleteValue := func([]byte) ([]byte, error) { return nil, Delete }
	write()
	if err := Change(path, func([]byte) ([]byte, error) { return nil, nil }); !errors.Is(err, ErrNoValue) {
		t.Fatalf("ordinary nil edit lost its refusal: %v", err)
	}
	if err := Change(path, deleteValue); err != nil {
		t.Fatal(err)
	}
	if data, err := Read(path); err != nil || data != nil {
		t.Fatalf("explicit edit deletion left %q, %v", data, err)
	}
	if err := Change(path, deleteValue); err != nil {
		t.Fatal("explicit deletion of an absent value", err)
	}
	write()
	if err := ChangeLimitContext(t.Context(), path, 1, deleteValue); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("delete must respect the edit's read bound: %v", err)
	}
	if err := ChangeLimitContext(t.Context(), path, 64, deleteValue); err != nil {
		t.Fatal(err)
	}
	if data, err := Read(path); err != nil || data != nil {
		t.Fatalf("bounded edit deletion left %q, %v", data, err)
	}
}

func TestChangeDeleteHonorsCommitRefusal(t *testing.T) {
	path := filepath.Join(t.TempDir(), "record")
	if err := Write(path, nil, []byte("kept")); err != nil {
		t.Fatal(err)
	}
	refused := errors.New("commit authorization no longer applies")
	ctx := WithCommitCheck(t.Context(), func() error { return refused })
	if err := ChangeLimitContext(ctx, path, 32, func([]byte) ([]byte, error) { return nil, Delete }); !errors.Is(err, refused) {
		t.Fatalf("delete did not return commit refusal: %v", err)
	}
	canceled, cancel := context.WithCancel(t.Context())
	defer cancel()
	if err := ChangeLimitContext(canceled, path, 32, func([]byte) ([]byte, error) {
		cancel()
		return nil, Delete
	}); !errors.Is(err, context.Canceled) {
		t.Fatalf("delete did not return caller cancellation: %v", err)
	}
	if data, err := Read(path); err != nil || string(data) != "kept" {
		t.Fatalf("refused edit left %q, %v", data, err)
	}
}

func TestChangeDeleteRefusesReplacedPlacementParent(t *testing.T) {
	root, side := t.TempDir(), t.TempDir()
	placement, err := NewPlacement(root, side)
	if err != nil {
		t.Fatal(err)
	}
	parent := filepath.Join(root, "data")
	path := filepath.Join(parent, "record")
	moved := filepath.Join(root, "previous")
	base := []byte("same bytes")
	if err := placement.Write(path, nil, base); err != nil {
		t.Fatal(err)
	}
	err = placement.Change(path, func([]byte) ([]byte, error) {
		// The lock is in the side placement. Replacing the data directory
		// here leaves a different parent under the originally admitted name.
		if err := os.Rename(parent, moved); err != nil {
			return nil, err
		}
		if err := os.Mkdir(parent, 0o700); err != nil {
			return nil, err
		}
		if err := os.WriteFile(path, base, 0o600); err != nil {
			return nil, err
		}
		return nil, Delete
	})
	if !errors.Is(err, ErrMoved) {
		t.Fatalf("delete did not reject the replaced parent: %v", err)
	}
	for _, candidate := range []string{path, filepath.Join(moved, "record")} {
		if data, err := os.ReadFile(candidate); err != nil || string(data) != string(base) {
			t.Fatalf("record under %s changed: %q, %v", candidate, data, err)
		}
	}
}

package cas

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func TestSetAsideKeepsGoodConcurrentReplacement(t *testing.T) {
	path := filepath.Join(t.TempDir(), "record")
	const limit = 32
	bad, good := []byte("damaged"), []byte("valid")
	if err := ReplaceLimit(path, limit, bad); err != nil {
		t.Fatal(err)
	}
	first, err := ReadLimitContext(t.Context(), path, limit)
	if err != nil || !bytes.Equal(first, bad) {
		t.Fatal("the first read did not see the damage", first, err)
	}
	if err := ReplaceLimit(path, limit, good); err != nil {
		t.Fatal(err)
	}
	damaged := func(data []byte) bool { return !bytes.Equal(data, good) }
	if moved, err := SetAside(path, limit, damaged, time.Now()); moved != "" || !errors.Is(err, ErrChanged) {
		t.Fatalf("the replacement must remain live: %q, %v", moved, err)
	}
	if final, err := ReadLimitContext(t.Context(), path, limit); err != nil || !bytes.Equal(final, good) {
		t.Fatal("the valid successor was changed", final, err)
	}
	if leaves, err := os.ReadDir(filepath.Dir(path)); err != nil || len(leaves) != 2 {
		t.Fatal("a refused archive left a new entry", leaves, err)
	}
}

func TestSetAsideUsesCanonicalLockAndKeepsExistingArchives(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "record")
	now := time.Date(2026, 12, 4, 3, 0, 0, 0, time.UTC)
	prefix := path + ".bad-20261204T030000.000000000Z"
	bad := []byte("damaged")
	for target, data := range map[string]string{path: string(bad), prefix: "first archive", prefix + "-2": "second archive"} {
		if err := os.WriteFile(target, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	ctx := t.Context()
	if deadline, ok := t.Deadline(); ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithDeadline(ctx, deadline)
		defer cancel()
	}
	entered, proceed := make(chan []byte, 1), make(chan struct{})
	release := sync.OnceFunc(func() { close(proceed) })
	defer release()
	type result struct {
		path string
		err  error
	}
	done := make(chan result, 1)
	damaged := func(data []byte) bool {
		entered <- data
		select {
		case <-proceed:
			return bytes.Equal(data, bad)
		case <-ctx.Done():
			return false
		}
	}
	go func() {
		moved, err := SetAside(path, 32, damaged, now)
		done <- result{moved, err}
	}()
	select {
	case data := <-entered:
		if !bytes.Equal(data, bad) {
			t.Fatal("predicate did not see the held record", data)
		}
	case result := <-done:
		t.Fatal("SetAside finished before entering the predicate", result)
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
		t.Fatalf("the predicate must run under the existing native process lock: acquired=%t, %v", acquired, err)
	}
	release()
	select {
	case result := <-done:
		if result.err != nil || filepath.Base(result.path) != filepath.Base(prefix+"-3") {
			t.Fatal("unexpected archive", result)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if _, err := os.Stat(path); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("the old name remains live", err)
	}
	for target, want := range map[string]string{prefix: "first archive", prefix + "-2": "second archive", prefix + "-3": string(bad)} {
		data, err := os.ReadFile(target)
		if err != nil || string(data) != want {
			t.Fatalf("archive %s: %q, %v", target, data, err)
		}
	}
}

func TestSetAsideArchivesOversizeWithoutInvokingPredicate(t *testing.T) {
	path := filepath.Join(t.TempDir(), "record")
	original := []byte("oversize record")
	if err := os.WriteFile(path, original, 0o600); err != nil {
		t.Fatal(err)
	}
	moved, err := SetAside(path, 1, func([]byte) bool {
		t.Error("an oversized record must bypass the content predicate")
		return false
	}, time.Now())
	if err != nil || moved == "" {
		t.Fatal(moved, err)
	}
	if data, err := os.ReadFile(moved); err != nil || !bytes.Equal(data, original) {
		t.Fatal("oversized record was not kept whole", data, err)
	}
	if moved, err := SetAside(path, 1, func([]byte) bool { return true }, time.Now()); moved != "" || !errors.Is(err, ErrChanged) {
		t.Fatal("an absent record must answer changed", moved, err)
	}
}

package worker

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func TestReplaceExecutableRetriesWindowsFileSharing(t *testing.T) {
	for _, tc := range []struct {
		name    string
		timeout time.Duration
		release bool
		want    string
	}{
		{name: "lock releases", timeout: 5 * time.Second, release: true, want: "new"},
		{name: "authorization expires", timeout: 100 * time.Millisecond, want: "old"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			source := filepath.Join(dir, "staged.exe")
			target := filepath.Join(dir, "worker.exe")
			if err := os.WriteFile(source, []byte("new"), 0600); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(target, []byte("old"), 0600); err != nil {
				t.Fatal(err)
			}
			lock, err := os.Open(target)
			if err != nil {
				t.Fatal(err)
			}
			var once sync.Once
			unlock := func() { once.Do(func() { _ = lock.Close() }) }
			defer unlock()
			if err := os.Rename(source, target); !executableReplaceBlocked(err) {
				t.Fatalf("expected the Windows handle to block replacement; got %v", err)
			}
			if tc.release {
				timer := time.AfterFunc(200*time.Millisecond, unlock)
				defer timer.Stop()
			}
			ctx, cancel := context.WithTimeout(context.Background(), tc.timeout)
			defer cancel()
			err = replaceExecutable(ctx, source, target)
			if tc.release && err != nil {
				t.Fatalf("replace after lock released: %v", err)
			}
			if !tc.release && !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("wanted replacement to stop at the deadline; got %v", err)
			}
			data, err := os.ReadFile(target)
			if err != nil || string(data) != tc.want {
				t.Fatalf("target = %q, want %q: %v", data, tc.want, err)
			}
		})
	}
}

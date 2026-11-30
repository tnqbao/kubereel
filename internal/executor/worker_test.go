package executor

import (
	"context"
	"strings"
	"testing"

	"github.com/tnqbao/kubereel/internal/storage"
)

func TestExecuteRejectsRetiredRemoteProvider(t *testing.T) {
	store, err := storage.NewFilesystem(t.TempDir(), 1<<20, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ctx := context.Background()
	if err := store.Put(ctx, "request.json", strings.NewReader(`{"provider":"retired-remote","type":"video","prompt":"test"}`)); err != nil {
		t.Fatal(err)
	}
	if err := Execute(ctx, store, "request.json", "output.mp4"); err == nil || !strings.Contains(err.Error(), "unsupported step provider") {
		t.Fatalf("got %v, want retired provider rejection", err)
	}
}

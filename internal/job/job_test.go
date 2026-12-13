package job_test

import (
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/QueenRose4444/gemini-runner/internal/job"
)

func TestCreateSameNameSameSecondGetsOwnFolder(t *testing.T) {
	dir := t.TempDir()
	seen := map[string]bool{}
	for i := 0; i < 5; i++ {
		j, err := job.Create(dir, "same name", io.Discard)
		if err != nil {
			t.Fatal(err)
		}
		if seen[j.Dir] {
			t.Fatalf("job %d reused folder %s", i, j.Dir)
		}
		seen[j.Dir] = true
		t.Cleanup(j.Close)
		if _, err := os.Stat(j.Dir); err != nil {
			t.Fatal(err)
		}
		if got := filepath.Base(j.Dir); got != j.Status.ID {
			t.Fatalf("Status.ID %q does not match folder %q", j.Status.ID, got)
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 5 {
		t.Fatalf("want 5 job folders, got %d", len(entries))
	}
}

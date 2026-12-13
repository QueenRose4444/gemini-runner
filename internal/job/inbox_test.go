package job_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/QueenRose4444/gemini-runner/internal/job"
)

// Messages queued beside a STOP stay in the inbox instead of being moved to
// sent/ and lost.
func TestTakeInboxStopKeepsMessages(t *testing.T) {
	dir := t.TempDir()
	if _, err := job.PutInbox(dir, "20261213-120000.000.txt", "hello"); err != nil {
		t.Fatal(err)
	}
	if _, err := job.PutInbox(dir, "STOP", ""); err != nil {
		t.Fatal(err)
	}
	os.MkdirAll(filepath.Join(dir, "inbox", "sent"), 0o755)
	items := job.TakeInbox(dir)
	if len(items) != 1 || !items[0].Stop || items[0].Left != 1 {
		t.Fatalf("items = %+v", items)
	}
	if _, err := os.Stat(filepath.Join(dir, "inbox", "20261213-120000.000.txt")); err != nil {
		t.Fatalf("message moved: %v", err)
	}
	// without a STOP, messages are taken as before
	items = job.TakeInbox(dir)
	if len(items) != 1 || items[0].Text != "hello" {
		t.Fatalf("items = %+v", items)
	}
}

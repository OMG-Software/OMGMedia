package disk

import (
	"errors"
	"os"
	"testing"
)

func TestFree(t *testing.T) {
	folder, err := os.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer folder.Close()
	if left, err := Free(folder); err != nil || left <= 0 {
		t.Errorf("there's room for %d bytes, %v", left, err)
	}
	if Full(errors.New("something else")) || Full(nil) {
		t.Error("other errors count as a full drive")
	}
}

package testmedia

import (
	"os"
	"os/exec"
	"testing"
)

func TestGenerate(t *testing.T) {
	for _, tool := range []string{"ffmpeg", "ffprobe"} {
		if _, err := exec.LookPath(tool); err != nil {
			if os.Getenv("CI") != "" {
				t.Fatalf("CI must have %s installed", tool)
			}
			t.Skipf("needs %s", tool)
		}
	}
	if err := Generate(t.Context(), t.TempDir()); err != nil {
		t.Error(err)
	}
}

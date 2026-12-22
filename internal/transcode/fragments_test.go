package transcode

import (
	"bufio"
	"bytes"
	"io"
	"math/rand/v2"
	"os/exec"
	"testing"

	"github.com/OMG-Software/OMGMedia/internal/testmedia"
)

func readAll(data []byte) (n int, err error) {
	f := fragments{r: bufio.NewReader(bytes.NewReader(data))}
	if _, err := f.start(); err != nil {
		return 0, err
	}
	for {
		next, err := f.next()
		if err == io.EOF {
			return n, nil
		}
		if err != nil {
			return n, err
		}
		if _, err := io.CopyN(io.Discard, f.r, next.media); err != nil {
			return n, err
		}
		n++
	}
}

// fragmented makes something to read.
func fragmented(t testing.TB) []byte {
	t.Helper()
	out, err := exec.Command("ffmpeg", "-v", "error", "-f", "lavfi", "-i", "testsrc2=size=64x64:rate=10:duration=3", "-f", "lavfi", "-i", "sine=duration=3",
		"-c:v", "libx264", "-c:a", "aac", "-movflags", "+frag_keyframe+empty_moov+default_base_moof+delay_moov", "-frag_duration", "1000000", "-f", "mp4", "-").Output()
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func FuzzFragments(f *testing.F) {
	if _, err := exec.LookPath("ffmpeg"); err == nil {
		f.Add(fragmented(f))
	}
	f.Add([]byte("\x00\x00\x00\x10moov\x00\x00\x00\x08trak"))
	f.Fuzz(func(t *testing.T, data []byte) {
		if n, _ := readAll(data); n > len(data)/16 {
			t.Errorf("%d fragments in %d bytes", n, len(data))
		}
	})
}

// ffmpeg makes this, but from files that could be made to confuse it.
func TestDamagedFragments(t *testing.T) {
	testmedia.Needed(t)
	good := fragmented(t)
	if n, err := readAll(good); err != nil || n < 3 {
		t.Fatalf("%d fragments, %v", n, err)
	}
	random := rand.New(rand.NewPCG(1, 2))
	for range 3000 {
		bad := bytes.Clone(good)
		for range 1 + random.IntN(4) {
			at := random.IntN(len(bad))
			if random.IntN(2) == 0 {
				at = random.IntN(min(len(bad), 1500)) // where the structure is
			}
			bad[at] = byte(random.IntN(256))
		}
		_, _ = readAll(bad[:random.IntN(len(bad)+1)]) // it must not panic, or go on for ever
	}
}

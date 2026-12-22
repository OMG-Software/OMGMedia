package media

import (
	"strings"
	"testing"
)

func TestEveryKindHasAMIMEType(t *testing.T) {
	prefix := map[Kind]string{Video: "video/", Audio: "audio/", Photo: "image/"}
	for ext, kind := range kinds {
		if got := MIMEType("x" + strings.ToUpper(ext)); !strings.HasPrefix(got, prefix[kind]) {
			t.Errorf("%s is %s, but its type is %s", ext, kind, got)
		}
	}
	if len(kinds) != len(mimeTypes) {
		t.Errorf("%d extensions but %d types", len(kinds), len(mimeTypes))
	}
}

func TestContainer(t *testing.T) {
	for _, tt := range [][3]string{
		{"a.mkv", "matroska,webm", Matroska}, {"a.WEBM", "matroska,webm", WebM}, {"a.m4a", "mov,mp4,m4a,3gp,3g2,mj2", MP4},
		{"a.jpg", "jpeg_pipe", "jpeg"}, {"a.avi", "avi", "avi"}, {"a.ts", "mpegts", MPEGTS},
	} {
		if got := Container(tt[0], &Info{Format: tt[1]}); got != tt[2] {
			t.Errorf("%v: got %s", tt, got)
		}
	}
}

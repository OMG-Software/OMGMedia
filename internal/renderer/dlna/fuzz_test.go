package dlna

import (
	"testing"

	"github.com/OMG-Software/OMGMedia/internal/media"
	"github.com/OMG-Software/OMGMedia/internal/playback"
	"github.com/OMG-Software/OMGMedia/internal/upnp"
)

func FuzzCapabilities(f *testing.F) {
	f.Add("http-get:*:video/mp4:DLNA.ORG_PN=AVC_MP4_BL_CIF15_AAC_520,http-get:*:audio/L16;rate=44100;channels=2:*,http-get:*:image/jpeg:*")
	info := &media.Info{Streams: []media.Stream{{Type: media.VideoStream, Codec: "h264", Width: 1920, Height: 1080}, {Index: 1, Type: media.AudioStream, Codec: "aac"}}}
	f.Fuzz(func(t *testing.T, sink string) {
		caps := capabilities(upnp.ParseFormats(sink), []string{"aac"})
		playback.Decide(playback.Media{Kind: media.Video, Container: media.MP4, Info: info}, caps, playback.Preferences{Outputs: []string{media.MPEGTS}})
	})
}

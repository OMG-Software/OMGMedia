package playback

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/OMG-Software/OMGMedia/internal/media"
)

// FuzzDecide stands for what a browser says it can play, and what ffprobe finds
// in a file.
func FuzzDecide(f *testing.F) {
	f.Add([]byte(`{"containers":[{"name":"mp4","video":["h264"],"audio":["aac","*"]}],"video":{"h264":{"width":-1,"frame_rate":1e300}},"hdr":["hdr10"],"subtitles":"maybe"}`),
		[]byte(`{"Format":"mov","Duration":-5,"Streams":[{"Type":"video","Codec":"h264","Width":99999999999,"Height":1},{"Index":1,"Type":"audio","Codec":"aac","Channels":-2},{"Index":2,"Type":"subtitle","Codec":"ass"}]}`), uint8(0))
	f.Add([]byte(`{"containers":null,"audio":{"":{}}}`), []byte(`{}`), uint8(1))
	kinds := []media.Kind{media.Video, media.Audio, media.Photo}
	f.Fuzz(func(t *testing.T, device, file []byte, kind uint8) {
		var caps Capabilities
		var info media.Info
		if json.Unmarshal(device, &caps) != nil || json.Unmarshal(file, &info) != nil {
			return
		}
		m := Media{Kind: kinds[int(kind)%len(kinds)], Container: media.MP4, Info: &info}
		d := Decide(m, caps, Preferences{Outputs: []string{media.HLS, media.MPEGTS, media.MP3}})
		if again := Decide(m, caps, Preferences{Outputs: []string{media.HLS, media.MPEGTS, media.MP3}}); !reflect.DeepEqual(d, again) {
			t.Errorf("it can't decide between %+v and %+v", d, again)
		}
		if _, err := json.Marshal(d); err != nil {
			t.Error(err)
		}
		ForCopy(m)
	})
}

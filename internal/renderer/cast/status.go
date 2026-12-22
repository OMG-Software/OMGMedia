package cast

import (
	"encoding/json"
	"errors"
	"math"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/OMG-Software/OMGMedia/internal/castv2"
	"github.com/OMG-Software/OMGMedia/internal/renderer"
)

const (
	// player is Google's Default Media Receiver, an app that every device has
	// and that plays whatever address it's given.
	player = "CC1AD845"
	// backdrop is what they show when nobody uses them.
	backdrop = "E8C28D3C"
)

// receiverStatus says what the device as a whole is doing.
type receiverStatus struct {
	Status struct {
		Applications []application `json:"applications"`
		Volume       *struct {
			Level       *float64 `json:"level"`
			Muted       *bool    `json:"muted"`
			ControlType string   `json:"controlType"`
		} `json:"volume"`
	} `json:"status"`
}

type application struct {
	AppID        string `json:"appId"`
	SessionID    string `json:"sessionId"`
	TransportID  string `json:"transportId"`
	IsIdleScreen bool   `json:"isIdleScreen"`
}

func (a application) idle() bool { return a.AppID == "" || a.AppID == backdrop || a.IsIdleScreen }

// mediaStatus says what the player is doing.
type mediaStatus struct {
	Session        int      `json:"mediaSessionId"`
	PlayerState    string   `json:"playerState"`
	IdleReason     string   `json:"idleReason"`
	CurrentTime    *float64 `json:"currentTime"`
	Rate           *float64 `json:"playbackRate"`
	ExtendedStatus *struct {
		PlayerState string `json:"playerState"`
	} `json:"extendedStatus"`
	// Media is left out if it's the same as before.
	Media *struct {
		ContentID string   `json:"contentId"`
		Duration  *float64 `json:"duration"`
	} `json:"media"`
}

type mediaStatuses struct {
	Status []mediaStatus `json:"status"`
}

func (s mediaStatus) status() renderer.Status {
	switch s.PlayerState {
	case "PLAYING":
		return renderer.Playing
	case "PAUSED":
		return renderer.Paused
	case "IDLE":
		if s.IdleReason == "" || (s.ExtendedStatus != nil && s.ExtendedStatus.PlayerState == "LOADING") {
			return renderer.Loading // it has only just been given something
		}
		return renderer.Stopped
	}
	return renderer.Loading // BUFFERING, LOADING, or something new
}

// decode reads what a device says. A field of the wrong type is as good as
// missing.
func decode(e castv2.Event, into any) bool {
	err := json.Unmarshal(e.Data, into)
	_, wrongType := errors.AsType[*json.UnmarshalTypeError](err)
	return err == nil || wrongType
}

// seconds turns a number of seconds into a time, however wrong the number.
func seconds(n float64) time.Duration {
	const most = 1000 * time.Hour
	if !(n > 0) {
		return 0
	}
	return time.Duration(min(n, most.Seconds()) * float64(time.Second))
}

func percent(level float64) int { return int(math.Round(min(max(level, 0), 1) * 100)) }

// refusals are the answers that mean no.
var refusals = map[string]string{
	"LOAD_FAILED":              "it can't play this",
	"LOAD_CANCELLED":           "it was given something else",
	"LAUNCH_ERROR":             "it can't start its player",
	"INVALID_PLAYER_STATE":     "it can't do that just now",
	"INVALID_REQUEST":          "it doesn't know how to do that",
	"INVALID_MEDIA_SESSION_ID": "it's no longer playing this",
}

// refused returns an error if an answer means no.
func refused(e castv2.Event) error {
	reason, ok := refusals[e.Type]
	if !ok {
		return nil
	}
	var why struct {
		Reason string  `json:"reason"`
		Code   float64 `json:"detailedErrorCode"`
	}
	if decode(e, &why) {
		if text := plain(why.Reason); text != "" {
			reason += " (" + text + ")"
		} else if why.Code > 0 && why.Code < 10_000 {
			reason += " (error " + strconv.Itoa(int(why.Code)) + ")"
		}
	}
	return &renderer.RefusedError{Reason: reason}
}

// plain returns a short text that's fit to show, or "". If it could repeat an
// address that it was given, that has a secret in it.
func plain(text string) string {
	if len(text) > 100 || strings.ContainsFunc(text, func(r rune) bool { return r == '/' || !unicode.IsPrint(r) }) {
		return ""
	}
	return text
}

package upnp

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// ProtocolInfo says how a file is sent and what's in it.
type ProtocolInfo struct {
	MIMEType string
	// Profile is the DLNA media profile. It must be left empty unless the
	// file is known to follow it, as a wrong one is worse than none.
	Profile string
	// Seek is how a device may move around in it.
	Seek Seek
	// Converted means it isn't the original.
	Converted bool
	// Image means it's shown rather than played.
	Image bool
}

// Seek is a way of moving to another part of a file.
type Seek string

const (
	NoSeek     Seek = "00"
	SeekBytes  Seek = "01"
	SeekTime   Seek = "10"
	SeekEither Seek = "11"
)

// The ways of sending something, for the transferMode.dlna.org header.
const (
	Streaming   = "Streaming" // as fast as it plays
	Interactive = "Interactive"
	Background  = "Background"
)

// Flags for DLNA.ORG_FLAGS.
const (
	flagStreaming   = 0x01000000
	flagInteractive = 0x00800000
	flagBackground  = 0x00400000
	flagStalling    = 0x00200000 // the connection may be left waiting, as when paused
	flagDLNA15      = 0x00100000 // the flags follow DLNA 1.5
)

// Mode returns the usual way of sending it.
func (p ProtocolInfo) Mode() string {
	if p.Image {
		return Interactive
	}
	return Streaming
}

// Features returns the DLNA parameters, as also sent in the
// contentFeatures.dlna.org header.
func (p ProtocolInfo) Features() string {
	flags := flagBackground | flagStalling | flagDLNA15
	if p.Image {
		flags |= flagInteractive
	} else {
		flags |= flagStreaming
	}
	var b strings.Builder
	if p.Profile != "" {
		b.WriteString("DLNA.ORG_PN=" + p.Profile + ";") // some devices only look for it at the start
	}
	converted := 0
	if p.Converted {
		converted = 1
	}
	fmt.Fprintf(&b, "DLNA.ORG_OP=%s;DLNA.ORG_CI=%d;DLNA.ORG_FLAGS=%08X%024d", p.Seek, converted, flags, 0)
	return b.String()
}

func (p ProtocolInfo) String() string { return "http-get:*:" + p.MIMEType + ":" + p.Features() }

// Format is something that a device says it can play.
type Format struct {
	MIMEType string // in lower case; may be * or, say, audio/*
	Profile  string // the DLNA media profile, or "" for any
}

// maxFormats is several times what the longest real lists hold.
const maxFormats = 2000

// ParseFormats reads the list that GetProtocolInfo returns. Devices are
// careless about these, so whatever makes no sense is left out.
func ParseFormats(list string) []Format {
	var found []Format
	seen := map[Format]bool{}
	for entry := range strings.SplitSeq(list, ",") {
		parts := strings.SplitN(strings.TrimSpace(entry), ":", 4)
		if len(parts) < 3 || (parts[0] != "http-get" && parts[0] != "*") {
			continue
		}
		mimeType, _, _ := strings.Cut(parts[2], ";") // such as audio/L16;rate=44100
		f := Format{MIMEType: strings.ToLower(strings.TrimSpace(mimeType))}
		if f.MIMEType != "*" && !strings.Contains(f.MIMEType, "/") {
			continue
		}
		if len(parts) == 4 {
			for parameter := range strings.SplitSeq(parts[3], ";") {
				if name, ok := strings.CutPrefix(strings.TrimSpace(parameter), "DLNA.ORG_PN="); ok {
					f.Profile = name
				}
			}
		}
		if seen[f] {
			continue
		}
		if len(found) == maxFormats {
			break
		}
		seen[f] = true
		found = append(found, f)
	}
	return found
}

// Time writes a time to seek to, as H:MM:SS. Devices needn't accept
// fractions.
func Time(d time.Duration) string {
	s := int64(max(d, 0).Seconds())
	return fmt.Sprintf("%d:%02d:%02d", s/3600, s/60%60, s%60)
}

// ParseTime reads a length of time as devices write them: H:MM:SS, perhaps
// with a fraction. It returns false for anything else, such as
// NOT_IMPLEMENTED.
func ParseTime(s string) (time.Duration, bool) {
	s, fraction, _ := strings.Cut(strings.TrimSpace(s), ".")
	parts := strings.Split(s, ":")
	if len(parts) != 3 {
		return 0, false
	}
	var total time.Duration
	for i, unit := range []time.Duration{time.Hour, time.Minute, time.Second} {
		n, err := strconv.ParseUint(parts[i], 10, 16)
		if err != nil {
			return 0, false
		}
		total += time.Duration(n) * unit
	}
	// The other way to write a fraction, F0/F1, is so rare that it's ignored.
	// Only digits will do, or it could be 1e300.
	if f, err := strconv.ParseFloat("0."+fraction, 64); err == nil && strings.Trim(fraction, "0123456789") == "" {
		total += time.Duration(f * float64(time.Second)).Round(time.Millisecond)
	}
	return total, true
}

// ParseTimeSeek reads a TimeSeekRange.dlna.org header, such as npt=335.1- or
// npt=0:05:35.1-0:06:00, and returns where it starts.
func ParseTimeSeek(s string) (time.Duration, bool) {
	s, ok := strings.CutPrefix(strings.TrimSpace(s), "npt=")
	from, _, isRange := strings.Cut(s, "-")
	if !ok || !isRange {
		return 0, false
	}
	if strings.Contains(from, ":") {
		return ParseTime(from)
	}
	f, err := strconv.ParseFloat(from, 64) // 1e3 is unusual, but harmless
	if err != nil || !(f >= 0 && f < 1e7) {
		return 0, false
	}
	return time.Duration(f * float64(time.Second)).Round(time.Millisecond), true
}

// TimeSeek writes the header that answers one. The length is left open, as an
// exact one is said to confuse some devices.
func TimeSeek(from time.Duration) string {
	return fmt.Sprintf("npt=%s.%03d-/*", Time(from), from.Milliseconds()%1000)
}

package upnp

import (
	"fmt"
	"strings"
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

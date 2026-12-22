package manage

import (
	"path/filepath"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/OMG-Software/OMGMedia/internal/library"
)

const (
	maxName   = 255 // bytes, which is the limit of nearly every filesystem
	maxFolder = 1024
)

var errBlank = refuse(Invalid, "A name can't be empty, or start or end with a space.")

// checkName checks a name that a user gave a file or a folder. It has to work
// everywhere that the drive may be used from, and so on Windows too. The error
// is for people.
func checkName(name string) error {
	switch {
	case name == "" || strings.TrimSpace(name) != name:
		return errBlank
	case !utf8.ValidString(name) || strings.ContainsFunc(name, func(r rune) bool { return !unicode.IsPrint(r) }):
		return refuse(Invalid, "A name can only have characters that can be seen.")
	case strings.ContainsAny(name, `/\:*?"<>|`):
		return refuse(Invalid, `A name can't have any of these in it: / \ : * ? " < > |`)
	case library.Ignored(name):
		return refuse(Invalid, "A name can't start with a dot, or be one that a system uses, as it would be hidden.")
	case strings.HasSuffix(name, "."):
		return refuse(Invalid, "A name can't end with a dot.")
	case reserved(name):
		return refuse(Invalid, "Windows doesn't allow that name, so another computer may not be able to open it.")
	case len(name) > maxName:
		return refuse(Invalid, "That name is too long.")
	}
	return nil
}

// reserved reports whether Windows keeps a name for a device. That goes for
// any extension too.
func reserved(name string) bool {
	base, _, _ := strings.Cut(strings.ToUpper(name), ".")
	base = strings.TrimRight(base, " ")
	if slices.Contains([]string{"CON", "PRN", "AUX", "NUL", "CONIN$", "CONOUT$"}, base) {
		return true
	}
	rest, ok := strings.CutPrefix(base, "COM")
	if !ok {
		rest, ok = strings.CutPrefix(base, "LPT")
	}
	return ok && strings.Contains("0123456789¹²³", rest) && utf8.RuneCountInString(rest) == 1
}

// folderPath checks and tidies a folder in a library that a user named, with /
// between its parts. "." is the library itself. A folder that's there already
// can have a name that we wouldn't give one.
func folderPath(folder string) (string, error) {
	folder = strings.Trim(folder, "/")
	if folder == "" || folder == "." {
		return ".", nil
	}
	if len(folder) > maxFolder {
		return "", refuse(Invalid, "That folder's path is too long.")
	}
	for part := range strings.SplitSeq(folder, "/") {
		if !selectable(part) {
			return "", refuse(Invalid, "That isn't a folder in this library.")
		}
	}
	// On Windows, a name can lead to a device or another drive. os.Root wouldn't
	// open it either.
	if !filepath.IsLocal(filepath.FromSlash(folder)) {
		return "", refuse(Invalid, "That isn't a folder in this library.")
	}
	return folder, nil
}

// selectable reports whether a name could be that of a folder with media, and
// can be sent to a browser and back.
func selectable(name string) bool {
	return name != "" && len(name) <= maxName && utf8.ValidString(name) && !strings.ContainsAny(name, "/\x00") && !library.Ignored(name)
}

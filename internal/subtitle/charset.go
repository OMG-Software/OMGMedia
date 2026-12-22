package subtitle

import (
	"bytes"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/encoding"
	"golang.org/x/text/encoding/charmap"
	"golang.org/x/text/encoding/japanese"
	"golang.org/x/text/encoding/korean"
	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/encoding/traditionalchinese"
	textunicode "golang.org/x/text/encoding/unicode"

	"github.com/OMG-Software/OMGMedia/internal/media"
)

// Old files don't say which characters their bytes stand for. A guess is
// checked by decoding the text: only the right one gives the letters that a
// language really uses. Of two equally good guesses, the first is taken.
var charsets = []struct {
	name      string
	encoding  encoding.Encoding
	languages string
	// letters are the ones besides a to z that the languages use. In another
	// alphabet, the ones used most come first.
	letters string
}{
	{"windows-1252", charmap.Windows1252, "fr it es pt ca gl eu", "éèàçùêôîâëïûœæÉÈÀÇÊÔÎòìóáíúñÑ¡¿üãõÁÓÍÚÃªº·"},
	{"windows-1252", charmap.Windows1252, "de sv da nb nn no fi nl is et ga id", "äöüßÄÖÜåæøÅÆØéëïðþýáíóúÞ"},
	{"windows-1250", charmap.Windows1250, "pl", "ąćęłńóśźżĄĆĘŁŃÓŚŹŻ"},
	{"windows-1250", charmap.Windows1250, "cs sk", "áčďéěíňóřšťúůýžľĺŕôäÁČĎÉĚÍŇÓŘŠŤÚŮÝŽĽ"},
	{"windows-1250", charmap.Windows1250, "hu", "áéíóöőúüűÁÉÍÓÖŐÚÜŰ"},
	{"windows-1250", charmap.Windows1250, "ro sq", "ăâîşţĂÂÎŞŢëç"},
	{"windows-1250", charmap.Windows1250, "hr sl bs", "čćđšžČĆĐŠŽ"},
	{"windows-1254", charmap.Windows1254, "tr", "çğıöşüâîÇĞİÖŞÜ"},
	{"windows-1257", charmap.Windows1257, "lt lv", "ąčęėįšųūžāēģīķļņĄČĘĖĮŠŲŪŽĀĒĢĪĶĻŅ"},
	{"windows-1258", charmap.Windows1258, "vi", "ăâđêôơưàáèéìíòóùúýĂÂĐÊÔƠƯ\u0300\u0301\u0303\u0309\u0323"},
	{"windows-1251", charmap.Windows1251, "ru uk bg sr mk kk", "оеаинтсрвлкмдпуяыьгзбчйхжшюцщэфъёіїєґјљњћџђ"},
	{"koi8-r", charmap.KOI8R, "ru", "оеаинтсрвлкмдпуяыьгзбчйхжшюцщэфъё"},
	{"ibm866", charmap.CodePage866, "ru", "оеаинтсрвлкмдпуяыьгзбчйхжшюцщэфъё"},
	{"windows-1253", charmap.Windows1253, "el", "αοιετσνηρκπμυλςωγδχθφβξζψάέήίόύώϊϋΐΰ"},
	{"windows-1255", charmap.Windows1255, "he", "יוהלארתבשמנםחדקעפגכסזטצןךףץ"},
	{"windows-1256", charmap.Windows1256, "ar fa ur", "اليومنرتبةعدسفهكقأحجشطصخضذثزءآإئغظؤىپچژگک،؟"},
	{"windows-874", charmap.Windows874, "th", "กขคงจชซญดตถทนบปผพฟภมยรลวศสหอฮะาำิีึืุูเแโใไ็่้์ๆั"},
	{"shift_jis", japanese.ShiftJIS, "ja", ""}, // the kana, which are asked about below
	{"euc-jp", japanese.EUCJP, "ja", ""},
	{"gb18030", simplifiedchinese.GB18030, "zh zh-Hans zh-CN", "的一是不了在人有我他这个们中来上大为和国地到以说时要就出会可也你对生能而子那得于着下自之年过发后作里用道行所然家种事成方多经么去法学如都同现当没动面起看定天分还进好小部其些主样理心她本前开但因只从想实日"},
	{"big5", traditionalchinese.Big5, "zh-Hant zh-TW zh-HK", "的一是不了在人有我他這個們中來上大為和國地到以說時要就出會可也你對生能而子那得於著下自之年過發後作裡用道行所然家種事成方多經麼去法學如都同現當沒動面起看定天分還進好小部其些主樣理心她本前開但因只從想實日"},
	{"euc-kr", korean.EUCKR, "ko", "이다는가을고에의하지한나은도어아리그기사니해있일로대자를시게서인들보거라여너마내요안수면정그런무없했잖우야왜"},
}

// common are characters that any language uses, which older character sets have
// in different places.
const common = "‘’“”„«»–—…♪°©®€£ \u200e\u200f　。、「」『』！？，：～・ー"

// sampleSize is how much text is enough to tell.
const sampleSize = 128 << 10

// Decode turns the bytes of a text file into text. Files from the web are in
// all kinds of character sets, and hardly any say which. language is what the
// text should be in, or "" if that isn't known. It also returns the name of
// the character set.
func Decode(data []byte, language string) (text, charset string) {
	read := func(e encoding.Encoding, name string) (string, string) {
		out, _ := e.NewDecoder().Bytes(data) // what makes no sense becomes U+FFFD
		return clean(string(out)), name
	}
	switch {
	case bytes.HasPrefix(data, []byte("\xef\xbb\xbf")):
		return clean(string(data[3:])), "utf-8"
	case bytes.HasPrefix(data, []byte("\xff\xfe")), bytes.HasPrefix(data, []byte("\xfe\xff")):
		return read(textunicode.UTF16(textunicode.LittleEndian, textunicode.UseBOM), "utf-16")
	}
	if order, ok := looksUTF16(data); ok {
		return read(textunicode.UTF16(order, textunicode.IgnoreBOM), "utf-16")
	}
	sample := data[:min(len(data), sampleSize)]
	if bad := invalid(sample, len(sample) < len(data)); bad == 0 || bad*50 < multibyte(sample) {
		// A little damage is no reason to think it's something else.
		return clean(string(data)), "utf-8"
	}
	best, most := 0, -1.0
	tag := media.Language(language)
	base, _, _ := strings.Cut(tag, "-")
	for i, c := range charsets {
		out, _ := c.encoding.NewDecoder().Bytes(sample)
		score := fit(string(out), c.letters, c.languages)
		for spoken := range strings.FieldsSeq(c.languages) {
			switch {
			case tag != "" && spoken == tag:
				score += 0.3 // enough to settle a doubt, but not to insist
			case tag != "" && spoken == base:
				score += 0.25
			}
		}
		if score > most {
			best, most = i, score
		}
	}
	return read(charsets[best].encoding, charsets[best].name)
}

// looksUTF16 recognises UTF-16 that doesn't say so. Every other byte of
// English or a time is 0.
func looksUTF16(data []byte) (textunicode.Endianness, bool) {
	sample := data[:min(len(data), 4096)&^1]
	var zeros [2]int
	for i, b := range sample {
		if b == 0 {
			zeros[i%2]++
		}
	}
	enough := len(sample) / 8
	switch {
	case len(sample) < 8:
	case zeros[1] > enough && zeros[0] < enough/4:
		return textunicode.LittleEndian, true
	case zeros[0] > enough && zeros[1] < enough/4:
		return textunicode.BigEndian, true
	}
	return textunicode.LittleEndian, false
}

// invalid counts the bytes that UTF-8 can't have there. If there was more, a
// character that's cut off at the end is fine.
func invalid(data []byte, more bool) (n int) {
	for len(data) > 0 {
		r, size := utf8.DecodeRune(data)
		if r == utf8.RuneError && size == 1 {
			if more && !utf8.FullRune(data) {
				return n
			}
			n++
		}
		data = data[size:]
	}
	return n
}

func multibyte(data []byte) (n int) {
	for len(data) > 0 {
		r, size := utf8.DecodeRune(data)
		if size > 1 && r != utf8.RuneError {
			n++
		}
		data = data[size:]
	}
	return n
}

// fit returns how much of the text, apart from ASCII, is what a language would
// have: about 1 for all of it, and below 0 for nonsense.
func fit(text, letters, languages string) float64 {
	kana := strings.HasPrefix(languages, "ja")
	first, _ := utf8.DecodeRuneInString(letters)
	latin, alphabet := unicode.Is(unicode.Latin, first), !kana && !unicode.Is(unicode.Han, first) && !unicode.Is(unicode.Hangul, first)
	often := "" // what more than half of the letters should be
	if !latin && alphabet {
		often = string([]rune(letters)[:8])
	}
	total, good, plain := 0.0, 0.0, 0.0
	last := ' '
	for i, r := range text {
		// No word is in two alphabets.
		if alphabet && !latin && unicode.IsLetter(last) && unicode.IsLetter(r) && (last < 0x80) != (r < 0x80) {
			good--
		}
		last = r
		if r < 0x80 {
			if unicode.IsLetter(r) {
				plain++
			}
			continue
		}
		total++
		switch {
		case r == utf8.RuneError && i > len(text)-8: // cut off
		case r == utf8.RuneError:
			good -= 5
		case strings.ContainsRune(often, r):
			good += 1.25
		case strings.ContainsRune(letters, r):
			good++
		case kana && r >= 0x3040 && r <= 0x30ff:
			good += 1.2
		case kana && r >= 0xff61 && r <= 0xff9f:
			// Kana of half the width are rare, and other languages' letters look
			// like them.
			good -= 0.5
		case strings.ContainsRune(common, r):
			good += 0.8
		case unicode.Is(unicode.Han, r), unicode.Is(unicode.Hangul, r):
			good += 0.45
		case unicode.IsLetter(r) && strings.ContainsRune(letters, unicode.ToLower(r)):
			good += 0.4
		case unicode.IsControl(r), unicode.Is(unicode.Co, r):
			good -= 2
		case unicode.IsLetter(r), unicode.IsMark(r):
		default:
			good -= 0.5
		}
	}
	if total == 0 {
		return 0
	}
	if latin && total > plain {
		return good/total - 1 // no language has more accents than plain letters
	}
	return good / total
}

// clean makes line ends the same, and takes out what no text should have.
func clean(text string) string {
	text = strings.NewReplacer("\r\n", "\n", "\r", "\n").Replace(strings.ToValidUTF8(text, "\uFFFD"))
	return strings.Map(func(r rune) rune {
		if (r < ' ' && r != '\n' && r != '\t') || (r >= 0x7f && r < 0xa0) || r == '\ufeff' || r == '\u2028' || r == '\u2029' {
			return -1
		}
		return r
	}, text)
}

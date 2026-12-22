package media

import "strings"

// languages lists the languages that subtitles and sound are usually in: the
// ISO 639-1 code, then the three-letter codes, then the name in English and in
// the language itself. Files use all of these.
const languages = `
ar ara arabic العربية
bg bul bulgarian български
bn ben bengali
bs bos bosnian bosanski
ca cat catalan català
cs cze ces czech čeština cesky
cy wel cym welsh cymraeg
da dan danish dansk
de ger deu german deutsch
el gre ell greek ελληνικά
en eng english
es spa esp spanish español espanol castellano
et est estonian eesti
eu baq eus basque euskara
fa per fas persian farsi فارسی
fi fin finnish suomi
fr fre fra french français francais
ga gle irish gaeilge
gl glg galician galego
he heb iw hebrew עברית
hi hin hindi हिन्दी
hr hrv croatian hrvatski
hu hun hungarian magyar
hy arm hye armenian
id ind indonesian
is ice isl icelandic íslenska
it ita italian italiano
ja jpn jap japanese 日本語
ka geo kat georgian
kk kaz kazakh
ko kor korean 한국어
lt lit lithuanian lietuvių
lv lav latvian latviešu
mk mac mkd macedonian македонски
ml mal malayalam
ms may msa malay
nb nob bokmål
nl dut nld dutch nederlands flemish
nn nno nynorsk
no nor norwegian norsk
pl pol polish polski
pt por portuguese português portugues
ro rum ron romanian română romana
ru rus russian русский
sk slo slk slovak slovenčina
sl slv slovenian slovene slovenščina
sq alb sqi albanian shqip
sr srp scc serbian srpski српски
sv swe swedish svenska
ta tam tamil
te tel telugu
th tha thai ไทย
tl tgl fil tagalog filipino
tr tur turkish türkçe turkce
uk ukr ukrainian українська
ur urd urdu
vi vie vietnamese
zh chi zho chinese mandarin 中文
`

// special are codes that say more than the language. chs and cht are common
// in the names of files, and pob comes from OpenSubtitles.
var special = map[string]string{
	"chs": "zh-Hans", "cht": "zh-Hant", "zhs": "zh-Hans", "zht": "zh-Hant", "sc": "zh-Hans", "tc": "zh-Hant",
	"简体": "zh-Hans", "繁體": "zh-Hant", "pob": "pt-BR", "brazilian": "pt-BR", "ptbr": "pt-BR", "lat": "es-419", "latino": "es-419",
}

var languageCodes = map[string]string{}

func init() {
	for line := range strings.Lines(languages) {
		names := strings.Fields(line)
		for _, name := range names {
			languageCodes[name] = names[0]
		}
	}
}

// Language turns a code or name of a language into the shortest BCP 47 tag, so
// that they can be compared: eng, English and en all give en, and pt_br gives
// pt-BR. It returns "" for one that it doesn't know.
func Language(name string) string {
	name = strings.ToLower(strings.TrimSpace(name))
	if tag, ok := special[name]; ok {
		return tag
	}
	first, rest, _ := strings.Cut(strings.ReplaceAll(name, "_", "-"), "-")
	code, ok := languageCodes[first]
	if !ok {
		return ""
	}
	if rest == "" {
		return code
	}
	region, _, _ := strings.Cut(rest, "-")
	switch {
	case len(region) == 4 && letters(region): // a script, such as Hans
		return code + "-" + strings.ToUpper(region[:1]) + region[1:]
	case len(region) == 2 && letters(region), region == "419":
		return code + "-" + strings.ToUpper(region)
	}
	return code
}

func letters(s string) bool {
	for _, r := range s {
		if r < 'a' || r > 'z' {
			return false
		}
	}
	return true
}

// SameLanguage reports whether two languages are the same, as far as can be
// told, whatever the region. Two that aren't known aren't.
func SameLanguage(a, b string) bool {
	a, _, _ = strings.Cut(Language(a), "-")
	b, _, _ = strings.Cut(Language(b), "-")
	return a != "" && a == b
}

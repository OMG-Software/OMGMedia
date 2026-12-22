package subtitle

import (
	"fmt"
	"strings"
	"testing"

	"golang.org/x/text/encoding"
	"golang.org/x/text/encoding/charmap"
	"golang.org/x/text/encoding/japanese"
	"golang.org/x/text/encoding/korean"
	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/encoding/traditionalchinese"
	textunicode "golang.org/x/text/encoding/unicode"
)

// Lines such as a film might have, written for these tests.
var dialogue = []struct {
	language string
	encoding encoding.Encoding
	charset  string
	text     string
}{
	{"fr", charmap.Windows1252, "windows-1252", "Où étais-tu hier soir ? Je t'ai cherché près de la forêt.\nÇa va, ne t'inquiète pas."},
	{"de", charmap.Windows1252, "windows-1252", "Können wir später darüber reden? Ich muss die Tür schließen.\nGrüß deine Mutter von mir."},
	{"es", charmap.Windows1252, "windows-1252", "¿Dónde está el niño? Mañana será otro día.\n¡Qué sorpresa verte aquí!"},
	{"pl", charmap.Windows1250, "windows-1250", "Gdzie byłeś wczoraj? Myślałem, że już nie wrócisz.\nChodź, zjemy coś ciepłego. Źle się czuję."},
	{"cs", charmap.Windows1250, "windows-1250", "Kde jsi byl? Řekl jsem ti, že přijdu později.\nPříště mi zavolej, ať vím, že žiješ."},
	{"hu", charmap.Windows1250, "windows-1250", "Hová mész ilyen későn? Nem tudom, mit akarsz tőlem.\nGyűjtsd össze a könyveket, és tűnj el innen."},
	{"tr", charmap.Windows1254, "windows-1254", "Dün akşam neredeydin? Seni çok aradım, ışıklar sönüktü.\nŞimdi gitmem gerekiyor, görüşürüz."},
	{"ru", charmap.Windows1251, "windows-1251", "Где ты был вчера вечером? Я тебя искал.\nПойдём домой, уже поздно и холодно."},
	{"ru", charmap.KOI8R, "koi8-r", "Где ты был вчера вечером? Я тебя искал.\nПойдём домой, уже поздно и холодно."},
	{"el", charmap.Windows1253, "windows-1253", "Πού ήσουν χθες το βράδυ; Σε έψαχνα παντού.\nΠάμε σπίτι, είναι αργά."},
	{"he", charmap.Windows1255, "windows-1255", "איפה היית אתמול בערב? חיפשתי אותך.\nבוא נלך הביתה, כבר מאוחר."},
	{"ar", charmap.Windows1256, "windows-1256", "أين كنت مساء أمس؟ لقد بحثت عنك.\nهيا نذهب إلى البيت، الوقت متأخر."},
	{"th", charmap.Windows874, "windows-874", "เมื่อคืนคุณอยู่ที่ไหน ฉันตามหาคุณ\nกลับบ้านกันเถอะ มันดึกแล้ว"},
	{"ja", japanese.ShiftJIS, "shift_jis", "昨日の夜はどこにいたの？ずっと探していたんだ。\nもう遅いから、家に帰ろう。"},
	{"ja", japanese.EUCJP, "euc-jp", "昨日の夜はどこにいたの？ずっと探していたんだ。\nもう遅いから、家に帰ろう。"},
	{"zh-Hans", simplifiedchinese.GB18030, "gb18030", "你昨天晚上在哪里？我一直在找你。\n我们回家吧，时间已经很晚了。"},
	{"zh-Hant", traditionalchinese.Big5, "big5", "你昨天晚上在哪裡？我一直在找你。\n我們回家吧，時間已經很晚了。"},
	{"ko", korean.EUCKR, "euc-kr", "어젯밤에 어디 있었어? 계속 찾았잖아.\n이제 집에 가자, 너무 늦었어."},
}

func srt(text string) string {
	var b strings.Builder
	for i, line := range strings.Split(text, "\n") {
		b.WriteString(fmt.Sprint(i+1) + "\r\n00:00:01,000 --> 00:00:02,500\r\n" + line + "\r\n\r\n")
	}
	return b.String()
}

func TestDecode(t *testing.T) {
	for _, tt := range dialogue {
		want := clean(srt(tt.text))
		data, err := tt.encoding.NewEncoder().String(srt(tt.text))
		if err != nil {
			t.Fatal(tt.language, err)
		}
		// With the language, without it, and with the wrong one, as files are
		// often misnamed.
		for _, hint := range []string{tt.language, "", "en"} {
			if got, charset := Decode([]byte(data), hint); got != want || charset != tt.charset {
				t.Errorf("%s in %s, taken for %q: read as %s:\n%s", tt.language, tt.charset, hint, charset, got)
			}
		}
		// Every text can be in Unicode.
		for name, e := range map[string]encoding.Encoding{
			"with a mark": textunicode.UTF8BOM, "plain": encoding.Nop,
			"UTF-16": textunicode.UTF16(textunicode.LittleEndian, textunicode.UseBOM), "UTF-16BE": textunicode.UTF16(textunicode.BigEndian, textunicode.UseBOM),
			"UTF-16 without a mark": textunicode.UTF16(textunicode.LittleEndian, textunicode.IgnoreBOM),
		} {
			data, err := e.NewEncoder().String(srt(tt.text))
			if err != nil {
				t.Fatal(err)
			}
			if got, charset := Decode([]byte(data), ""); got != want || !strings.HasPrefix(charset, "utf-") {
				t.Errorf("%s, %s: read as %s:\n%s", tt.language, name, charset, got)
			}
		}
	}
	for name, tt := range map[string]struct{ data, want, charset string }{
		"nothing":         {"", "", "utf-8"},
		"plain":           {"Hello", "Hello", "utf-8"},
		"damaged":         {strings.Repeat("é", 100) + "\xff", strings.Repeat("é", 100) + "\uFFFD", "utf-8"},
		"controls":        {"a\x00b\x1b[31mc\u0085d\re", "ab[31mcd\ne", "utf-8"},
		"a single accent": {"Caf\xe9", "Café", "windows-1252"},
	} {
		if got, charset := Decode([]byte(tt.data), ""); got != tt.want || charset != tt.charset {
			t.Errorf("%s: got %q in %s", name, got, charset)
		}
	}
}

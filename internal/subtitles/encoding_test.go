package subtitles

import (
	"bytes"
	"strings"
	"testing"

	"golang.org/x/text/encoding"
	"golang.org/x/text/encoding/charmap"
	"golang.org/x/text/encoding/unicode"
)

const (
	polishText = "1\n00:00:01,000 --> 00:00:04,000\nZażółć gęślą jaźń. Śpiący łoś pije wodę.\n\n" +
		"2\n00:00:05,000 --> 00:00:08,000\nŹródło świętości, ćma nad łąką, gałąź się łamie.\n"
	frenchText = "1\n00:00:01,000 --> 00:00:04,000\nÀ côté de la fenêtre, le garçon répète: « Où êtes-vous allés cet été ? »\n\n" +
		"2\n00:00:05,000 --> 00:00:08,000\nC'était déjà très tard; nous étions fatigués après la soirée.\n"
)

func encode(t *testing.T, enc encoding.Encoding, s string) []byte {
	t.Helper()
	b, err := enc.NewEncoder().Bytes([]byte(s))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestToUTF8(t *testing.T) {
	tests := []struct {
		name string
		data []byte
		lang string
		want string
	}{
		{"utf-8 kept", []byte(polishText), "pl", polishText},
		{"utf-8 BOM removed", append(append([]byte{}, bomUTF8...), polishText...), "pl", polishText},
		{"windows-1250", encode(t, charmap.Windows1250, polishText), "pl", polishText},
		{"iso-8859-2", encode(t, charmap.ISO8859_2, polishText), "pl", polishText},
		{"windows-1252", encode(t, charmap.Windows1252, frenchText), "fr", frenchText},
		{"utf-16le with BOM", encode(t, unicode.UTF16(unicode.LittleEndian, unicode.UseBOM), polishText), "pl", polishText},
		{"utf-16be with BOM", encode(t, unicode.UTF16(unicode.BigEndian, unicode.UseBOM), frenchText), "fr", frenchText},
		{
			"windows-1251", encode(t, charmap.Windows1251, "1\n00:00:01,000 --> 00:00:02,000\nПривет, как дела? Всё хорошо, спасибо.\n"), "ru",
			"1\n00:00:01,000 --> 00:00:02,000\nПривет, как дела? Всё хорошо, спасибо.\n",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, _, err := toUTF8(tt.data, tt.lang)
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != tt.want {
				t.Errorf("got %q\nwant %q", got, tt.want)
			}
		})
	}
}

func TestToUTF8KeepsValidInputUnchanged(t *testing.T) {
	in := []byte(frenchText)
	out, enc, err := toUTF8(in, "fr")
	if err != nil || enc != "UTF-8" || !bytes.Equal(in, out) {
		t.Fatalf("got %q %q %v", out, enc, err)
	}
}

func TestManagerUTF8KeepsUndetectableBytes(t *testing.T) {
	var logs logBuffer
	m := NewService(t.Context(), Options{Logger: testLogger(&logs)})
	defer m.Close()
	in := []byte{0x80, 0x81, 0x82, 0x83, 0x84, 0x85, 0x86, 0x87}
	if _, _, err := toUTF8(in, "en"); err == nil {
		t.Fatal("test input was expected to be undetectable")
	}
	if out := m.utf8(in, "en"); !bytes.Equal(out, in) {
		t.Fatalf("got %x, want the original bytes", out)
	}
	if !strings.Contains(logs.String(), "unknown text encoding") {
		t.Errorf("failure not logged: %s", logs.String())
	}
}

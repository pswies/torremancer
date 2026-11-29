package subtitles

import "testing"

func TestDetectLanguage(t *testing.T) {
	tests := []struct {
		name string
		want string
	}{
		{"Movie.en", "en"},
		{"Movie.2010.1080p.BluRay.x264-GRP.eng", "en"},
		{"English", "en"},
		{"2_Polish", "pl"},
		{"3_English", "en"},
		{"Movie.pl", "pl"},
		{"Movie.pol", "pl"},
		{"Movie.de", "de"},
		{"Movie.ger", "de"},
		{"Movie.deu", "de"},
		{"Movie.fre", "fr"},
		{"Movie.fra", "fr"},
		{"Movie.French", "fr"},
		{"Movie.pt-BR", "pt-br"},
		{"Movie.pt_br", "pt-br"},
		{"Brazilian Portuguese", "pt-br"},
		{"Movie.Brazilian.Portuguese", "pt-br"},
		{"Movie.Portuguese", "pt"},
		{"Movie.por", "pt"},
		{"Movie.chi", "zh"},
		{"Movie.zho", "zh"},
		{"Movie.chs", "zh"},
		{"Movie.en.sdh", "en"},
		{"Movie.en.forced.sdh", ""},
		{"Movie.eng.hi", "en"},
		{"Movie.hi", "hi"},
		{"Movie.Spanish.Latin", "es"},
		{"sintel_en", "en"},
		{"Sintel (2010).eng", "en"},
		{"Movie.2010.1080p", ""},
		{"Movie", ""},
		{"en", "en"},
		{"It.Came.from.Night.Harbor.2014", ""},
		{"", ""},
	}
	for _, tt := range tests {
		if got := detectLanguage(tt.name); got != tt.want {
			t.Errorf("detectLanguage(%q) = %q, want %q", tt.name, got, tt.want)
		}
	}
}

func TestLookupLanguage(t *testing.T) {
	tests := []struct {
		code, b, t, name, os, legacy string
	}{
		{"pl", "pol", "pol", "Polish", "pl", "pol"},
		{"en", "eng", "eng", "English", "en", "eng"},
		{"de", "ger", "deu", "German", "de", "ger"},
		{"fr", "fre", "fra", "French", "fr", "fre"},
		{"es", "spa", "spa", "Spanish", "es", "spa"},
		{"pt", "por", "por", "Portuguese", "pt-pt", "por"},
		{"pt-br", "pob", "pob", "Brazilian Portuguese", "pt-br", "pob"},
		{"zh", "chi", "zho", "Chinese", "zh-cn", "chi"},
		{"PL", "pol", "pol", "Polish", "pl", "pol"},
		{"xx", "xx", "xx", "xx", "xx", "xx"},
	}
	for _, tt := range tests {
		l := LookupLanguage(tt.code)
		if l.B != tt.b || l.T != tt.t || l.Name != tt.name || l.OpenSubtitles != tt.os || l.Legacy != tt.legacy {
			t.Errorf("LookupLanguage(%q) = %+v", tt.code, l)
		}
	}
}

func TestMatchesTrack(t *testing.T) {
	tests := []struct {
		lang, legacy, ietf string
		want               bool
	}{
		{"en", "eng", "", true},
		{"en", "eng", "en-US", true},
		{"en", "und", "en", true},
		{"de", "ger", "", true},
		{"de", "deu", "", true},
		{"de", "eng", "de-DE", true},
		{"pl", "eng", "", false},
		{"pl", "pol", "", true},
		{"pt-br", "por", "pt-BR", true},
		{"pt-br", "por", "", false},
		{"pt-br", "por", "pt-PT", false},
		{"pt", "por", "pt-BR", false},
		{"pt", "por", "", true},
		{"zh", "chi", "", true},
		{"zh", "und", "zh-Hans", true},
		{"en", "und", "", false},
	}
	for _, tt := range tests {
		l := LookupLanguage(tt.lang)
		if got := l.matchesTrack(tt.legacy, tt.ietf); got != tt.want {
			t.Errorf("%s matchesTrack(%q, %q) = %v, want %v", tt.lang, tt.legacy, tt.ietf, got, tt.want)
		}
	}
}

func TestMatchesSiteName(t *testing.T) {
	br := LookupLanguage("pt-br")
	for _, label := range []string{"Brazilian Portuguese", "Brazillian Portuguese", " portuguese (brazilian) "} {
		if !br.matchesSiteName(label) {
			t.Errorf("pt-br should match %q", label)
		}
	}
	if br.matchesSiteName("Portuguese") {
		t.Error("pt-br should not match Portuguese")
	}
	fa := LookupLanguage("fa")
	if !fa.matchesSiteName("Farsi/Persian") {
		t.Error("fa should match Farsi/Persian")
	}
}

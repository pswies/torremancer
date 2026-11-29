package subtitles

import (
	"strings"
	"unicode"
)

// Language describes one subtitle language and the codes and names each
// consumer uses for it.
type Language struct {
	// Code is the configured form: ISO 639-1, optionally with a region
	// ("pt-br").
	Code string
	// B and T are the ISO 639-2 bibliographic and terminology codes; they
	// differ only for a few languages (ger/deu, fre/fra, chi/zho).
	B, T string
	// Name is the English name ("Polish").
	Name string
	// Aliases are further lowercase tokens that name the language in file
	// names: native names and common abbreviations.
	Aliases []string
	// OpenSubtitles is the language code of the api.opensubtitles.com API.
	OpenSubtitles string
	// Legacy is the sublanguageid of the opensubtitles.org REST API.
	Legacy string
	// SiteNames are the language labels used by the scraped sites (YIFY
	// Subtitles, Subf2m, Gestdown); Name is tried when empty.
	SiteNames []string
}

var languages = []Language{
	{Code: "en", B: "eng", T: "eng", Name: "English", Aliases: []string{"anglais", "englisch", "ingles", "inglese"}},
	{Code: "pl", B: "pol", T: "pol", Name: "Polish", Aliases: []string{"polski", "polish", "pol"}},
	{Code: "de", B: "ger", T: "deu", Name: "German", Aliases: []string{"deutsch", "ger", "deu"}},
	{Code: "fr", B: "fre", T: "fra", Name: "French", Aliases: []string{"francais", "français", "vf", "vff"}},
	{Code: "es", B: "spa", T: "spa", Name: "Spanish", Aliases: []string{"espanol", "español", "castellano", "esp"}},
	{Code: "pt", B: "por", T: "por", Name: "Portuguese", Aliases: []string{"português"}, OpenSubtitles: "pt-pt"},
	{
		Code: "pt-br", B: "pob", T: "pob", Name: "Brazilian Portuguese",
		Aliases:   []string{"brazilian", "brazil", "ptbr", "pob"},
		SiteNames: []string{"Brazilian Portuguese", "Brazillian Portuguese", "Portuguese (Brazilian)"},
	},
	{Code: "it", B: "ita", T: "ita", Name: "Italian", Aliases: []string{"italiano"}},
	{Code: "nl", B: "dut", T: "nld", Name: "Dutch", Aliases: []string{"nederlands"}},
	{Code: "sv", B: "swe", T: "swe", Name: "Swedish", Aliases: []string{"svenska"}},
	{Code: "da", B: "dan", T: "dan", Name: "Danish", Aliases: []string{"dansk"}},
	{Code: "no", B: "nor", T: "nor", Name: "Norwegian", Aliases: []string{"norsk", "nob", "nb"}},
	{Code: "fi", B: "fin", T: "fin", Name: "Finnish", Aliases: []string{"suomi"}},
	{Code: "is", B: "ice", T: "isl", Name: "Icelandic"},
	{Code: "cs", B: "cze", T: "ces", Name: "Czech", Aliases: []string{"cesky", "čeština", "cz"}},
	{Code: "sk", B: "slo", T: "slk", Name: "Slovak", Aliases: []string{"slovensky"}},
	{Code: "sl", B: "slv", T: "slv", Name: "Slovenian", Aliases: []string{"slovene", "slovenski"}},
	{Code: "hu", B: "hun", T: "hun", Name: "Hungarian", Aliases: []string{"magyar"}},
	{Code: "ro", B: "rum", T: "ron", Name: "Romanian", Aliases: []string{"romana", "română"}},
	{Code: "bg", B: "bul", T: "bul", Name: "Bulgarian"},
	{Code: "hr", B: "hrv", T: "hrv", Name: "Croatian", Aliases: []string{"hrvatski"}},
	{Code: "sr", B: "srp", T: "srp", Name: "Serbian", Aliases: []string{"srpski"}},
	{Code: "bs", B: "bos", T: "bos", Name: "Bosnian"},
	{Code: "mk", B: "mac", T: "mkd", Name: "Macedonian"},
	{Code: "sq", B: "alb", T: "sqi", Name: "Albanian"},
	{Code: "el", B: "gre", T: "ell", Name: "Greek", Aliases: []string{"gr"}},
	{Code: "tr", B: "tur", T: "tur", Name: "Turkish", Aliases: []string{"turkce", "türkçe"}},
	{Code: "ru", B: "rus", T: "rus", Name: "Russian", Aliases: []string{"russkij"}},
	{Code: "uk", B: "ukr", T: "ukr", Name: "Ukrainian"},
	{Code: "be", B: "bel", T: "bel", Name: "Belarusian"},
	{Code: "lt", B: "lit", T: "lit", Name: "Lithuanian"},
	{Code: "lv", B: "lav", T: "lav", Name: "Latvian"},
	{Code: "et", B: "est", T: "est", Name: "Estonian"},
	{Code: "ka", B: "geo", T: "kat", Name: "Georgian"},
	{Code: "hy", B: "arm", T: "hye", Name: "Armenian"},
	{Code: "he", B: "heb", T: "heb", Name: "Hebrew", Aliases: []string{"iw"}},
	{Code: "ar", B: "ara", T: "ara", Name: "Arabic"},
	{Code: "fa", B: "per", T: "fas", Name: "Persian", Aliases: []string{"farsi"}, SiteNames: []string{"Farsi/Persian", "Persian"}},
	{Code: "hi", B: "hin", T: "hin", Name: "Hindi"},
	{Code: "bn", B: "ben", T: "ben", Name: "Bengali"},
	{Code: "ur", B: "urd", T: "urd", Name: "Urdu"},
	{Code: "ta", B: "tam", T: "tam", Name: "Tamil"},
	{Code: "te", B: "tel", T: "tel", Name: "Telugu"},
	{Code: "ml", B: "mal", T: "mal", Name: "Malayalam"},
	{Code: "th", B: "tha", T: "tha", Name: "Thai"},
	{Code: "vi", B: "vie", T: "vie", Name: "Vietnamese"},
	{Code: "id", B: "ind", T: "ind", Name: "Indonesian", Aliases: []string{"bahasa"}},
	{Code: "ms", B: "may", T: "msa", Name: "Malay"},
	{Code: "tl", B: "tgl", T: "tgl", Name: "Tagalog", Aliases: []string{"filipino"}},
	{Code: "zh", B: "chi", T: "zho", Name: "Chinese", Aliases: []string{"chs", "cht", "zhs", "zht", "mandarin"}, OpenSubtitles: "zh-cn"},
	{Code: "ja", B: "jpn", T: "jpn", Name: "Japanese", Aliases: []string{"jp"}},
	{Code: "ko", B: "kor", T: "kor", Name: "Korean", Aliases: []string{"kr"}},
	{Code: "ca", B: "cat", T: "cat", Name: "Catalan"},
	{Code: "eu", B: "baq", T: "eus", Name: "Basque"},
	{Code: "gl", B: "glg", T: "glg", Name: "Galician"},
	{Code: "eo", B: "epo", T: "epo", Name: "Esperanto"},
}

var languageByCode = func() map[string]*Language {
	m := make(map[string]*Language, len(languages))
	for i := range languages {
		l := &languages[i]
		if l.OpenSubtitles == "" {
			l.OpenSubtitles = l.Code
		}
		if l.Legacy == "" {
			l.Legacy = l.B
		}
		if len(l.SiteNames) == 0 {
			l.SiteNames = []string{l.Name}
		}
		m[l.Code] = l
	}
	return m
}()

// tokenLanguage maps every lowercase token that may name a language in a
// file name to the configured code.
var tokenLanguage = func() map[string]string {
	m := make(map[string]string)
	for i := range languages {
		l := &languages[i]
		for _, tok := range append([]string{l.Code, l.B, l.T, strings.ToLower(l.Name)}, l.Aliases...) {
			tok = strings.ToLower(tok)
			if _, taken := m[tok]; !taken {
				m[tok] = l.Code
			}
		}
	}
	return m
}()

// LookupLanguage returns the table entry for a configured language code.
// Unknown codes get a minimal entry that uses the code itself everywhere.
func LookupLanguage(code string) Language {
	code = strings.ToLower(strings.TrimSpace(code))
	if l, ok := languageByCode[code]; ok {
		return *l
	}
	return Language{Code: code, B: code, T: code, Name: code, OpenSubtitles: code, Legacy: code, SiteNames: []string{code}}
}

// matchesSiteName reports whether label, a language label scraped from a
// site, names l.
func (l *Language) matchesSiteName(label string) bool {
	label = strings.TrimSpace(label)
	for _, n := range l.SiteNames {
		if strings.EqualFold(label, n) {
			return true
		}
	}
	return false
}

// matchesTrack reports whether a Matroska track's language belongs to l.
// ietf is the BCP 47 tag from LanguageIETF and takes precedence; legacy is
// the ISO 639-2 code from Language.
func (l *Language) matchesTrack(legacy, ietf string) bool {
	if ietf != "" {
		tag := strings.ToLower(ietf)
		primary, region, _ := strings.Cut(tag, "-")
		if i := strings.IndexByte(region, '-'); i >= 0 {
			region = region[:i]
		}
		wantPrimary, wantRegion, _ := strings.Cut(l.Code, "-")
		if wantRegion != "" {
			return primary == wantPrimary && region == wantRegion
		}
		if primary == "pt" && region == "br" && l.Code == "pt" {
			return false
		}
		return primary == wantPrimary || primary == l.B || primary == l.T
	}
	code := strings.ToLower(legacy)
	return code == l.B || code == l.T
}

// subtitleQualifiers are file-name tokens that describe a subtitle variant
// and may follow the language code ("Movie.en.sdh.srt").
var subtitleQualifiers = map[string]bool{
	"sdh": true, "hi": true, "cc": true, "full": true, "default": true, "srt": true, "subs": true, "sub": true,
}

// detectLanguage returns the configured-form code of the language named in
// a subtitle file's base name (extension removed), or "" when it names
// none. Two- and three-letter codes count only at the end of the name, after
// any variant qualifiers, because short codes collide with title words
// ("It", "Up"); English and native names count anywhere ("2_Polish",
// "English").
func detectLanguage(base string) string {
	tokens := splitTokens(base)
	if len(tokens) == 0 {
		return ""
	}
	end := len(tokens)
	for end > 1 && subtitleQualifiers[tokens[end-1]] {
		if _, ok := tokenLanguage[tokens[end-2]]; !ok && !subtitleQualifiers[tokens[end-2]] {
			break
		}
		end--
	}
	last := tokens[end-1]
	if end >= 2 && last == "br" && (tokens[end-2] == "pt" || tokens[end-2] == "por") {
		return "pt-br"
	}
	if end >= 2 && (last == "pt" || last == "por" || last == "portuguese") && (tokens[end-2] == "brazilian" || tokens[end-2] == "br") {
		return "pt-br"
	}
	if code, ok := tokenLanguage[last]; ok {
		return code
	}
	for i := len(tokens) - 1; i >= 0; i-- {
		tok := tokens[i]
		if len([]rune(tok)) < 4 {
			continue
		}
		if tok == "portuguese" && i > 0 && tokens[i-1] == "brazilian" {
			return "pt-br"
		}
		if code, ok := tokenLanguage[tok]; ok {
			return code
		}
	}
	return ""
}

// splitTokens lowercases s and splits it at every character that is
// neither a letter nor a digit.
func splitTokens(s string) []string {
	return strings.FieldsFunc(strings.ToLower(s), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
}

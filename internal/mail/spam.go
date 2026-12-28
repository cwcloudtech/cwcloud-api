package mail

import (
	"math"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"

	"cwcloud-api/internal/py"
)

// minLanguageProbability is what a language needs to be trusted.
const minLanguageProbability = 0.5

// The language of a few words is often a guess ("Ceci est un test" is French at 0.45,
// "Merci de me rappeler" Romanian at 0.53): a sentence shorter than shortMessage
// characters is only refused for its language when it's sure.
const (
	shortMessage            = 50
	sureLanguageProbability = 0.9
)

var (
	allowedLanguages = map[string]bool{"fr": true, "en": true, "de": true, "it": true, "es": true}
	arabic           = regexp.MustCompile(`[\x{0600}-\x{06FF}\x{0750}-\x{077F}\x{08A0}-\x{08FF}]`)
)

// entropy is the Shannon entropy of the characters, in bits.
func entropy(s string) float64 {
	n := float64(utf8.RuneCountInString(s))
	order, counts := frequencies(s)
	e := 0.0
	for _, r := range order {
		p := float64(counts[r]) / n
		e -= p * math.Log2(p)
	}
	return e
}

func frequencies(s string) ([]rune, map[rune]int) {
	order, counts := []rune{}, map[rune]int{}
	for _, r := range s {
		if counts[r] == 0 {
			order = append(order, r)
		}
		counts[r]++
	}
	return order, counts
}

// latinLetters are the lowercase Latin letters of a text, without their accents.
func latinLetters(s string) string {
	return strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' {
			return r
		}
		return -1
	}, norm.NFKD.String(strings.ToLower(s)))
}

type letters struct{ total, alnum, alpha, latin, vowels int }

func count(s string) letters {
	var l letters
	for _, r := range s {
		l.total++
		if unicode.IsLetter(r) {
			l.alpha++
		}
		if unicode.IsLetter(r) || unicode.IsNumber(r) {
			l.alnum++
		}
		low := unicode.ToLower(r)
		if low >= 'a' && low <= 'z' {
			l.latin++
		}
		if r != 'İ' && strings.ContainsRune("aeiouy", low) {
			l.vowels++
		}
	}
	return l
}

// gibberish tells whether a message looks like random characters, and why.
func gibberish(message string) (bool, string) {
	const refused, accepted = "gibberish", "message_acceptable"
	t := py.Strip(message)
	l := count(t)
	n := float64(l.total)
	if l.total < 8 {
		return true, "message_too_short"
	}
	isArabic := arabic.MatchString(t)
	vowels := float64(l.vowels) / float64(max(1, l.alpha))
	alnum := float64(l.alnum) / n
	blanks := strings.Count(t, " ")

	// a short message is only refused when it's really like a random token
	if l.total <= 12 {
		if blanks == 0 && alnum > 0.95 && !isArabic && l.latin > 0 && l.alpha >= 6 && vowels < 0.15 && entropy(t) > 3.2 {
			return true, refused
		}
		return false, accepted
	}

	// not enough spaces, or of punctuation
	if (float64(blanks)/n < 0.03 && l.total > 20) || (alnum > 0.92 && blanks == 0) {
		return true, refused
	}
	if l.latin > 0 && !isArabic && vowels < 0.20 {
		return true, refused
	}

	// A high entropy is often random. Measured on the Latin letters only: the case, the
	// digits, the punctuation and the Markdown of a real message raise the one of the
	// whole text above the threshold (a French demo request scored 4.47), while its
	// letters stay around 3.9 and random ones reach 4.6. The Arabic isn't measured.
	if !isArabic {
		measured := latinLetters(t)
		if len(measured) < 25 {
			measured = t
		}
		if l.total > 25 && entropy(measured) > 4.3 {
			return true, refused
		}
	}

	// too many repetitions of the same character
	_, counts := frequencies(t)
	most := 0
	for _, c := range counts {
		most = max(most, c)
	}
	if float64(most)/n > 0.35 {
		return true, refused
	}
	return false, accepted
}

// shortSentence tells whether a text is a few words: at least three, made of Latin letters only
// (no digit, link nor markup), which random tokens aren't.
func shortSentence(t string) bool {
	words := strings.Fields(t)
	if len(words) < 3 || utf8.RuneCountInString(t) >= shortMessage {
		return false
	}
	letters := 0
	for _, w := range words {
		w = strings.Trim(w, ".,;:!?()\"«»…")
		if strings.ContainsFunc(w, func(r rune) bool { return !unicode.Is(unicode.Latin, r) && !strings.ContainsRune("'’-", r) }) {
			return false
		}
		if strings.ContainsFunc(w, unicode.IsLetter) {
			letters++
		}
	}
	return letters >= 3
}

// CheckMessage is the spam filter: whether the message is acceptable, and the reason.
func CheckMessage(message string) (ok bool, code string) {
	if bad, code := gibberish(message); bad {
		return false, code
	}
	t := py.Strip(message)
	if arabic.MatchString(t) {
		return true, "ok_ar"
	}
	lang, probability, err := detectLanguage(t)
	switch {
	case err == nil && lang == "ar":
		return true, "ok_ar"
	case err == nil && allowedLanguages[lang] && probability >= minLanguageProbability:
		return true, "ok_" + lang
	case err == nil && probability < sureLanguageProbability && shortSentence(t):
		return true, "message_acceptable"
	case err != nil || !allowedLanguages[lang]:
		return false, "lang_not_allowed"
	}
	return false, "low_confidence_lang"
}

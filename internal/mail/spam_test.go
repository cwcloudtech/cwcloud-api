package mail

import "testing"

func TestShortSentences(t *testing.T) {
	for _, message := range []string{
		"Ceci est un test", "Ceci est un test.", "Merci de me rappeler", "Hello, I need help",
		"Demande de devis", "This is a test", "Besoin d'aide svp",
	} {
		if ok, code := CheckMessage(message); !ok {
			t.Errorf("CheckMessage(%q) is refused: %s", message, code)
		}
	}
	for _, message := range []string{
		"VZOhc6bf", "aaaaaaaa", "!!!!!!!!", "http://x.io", "oS njELH s9", "asdkj qweoi zxcmn",
		"Xkqv zrtp wmnb", "Kup teraz tanie leki", "а быстрый о", "Dit is een goedkope lening voor u",
		"# ok demo\n\n- **a** `x`\n- JuFcv\n",
	} {
		if ok, code := CheckMessage(message); ok {
			t.Errorf("CheckMessage(%q) is accepted: %s", message, code)
		}
	}
}

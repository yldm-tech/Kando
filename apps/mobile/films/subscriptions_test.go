package films

import "testing"

// A subscription's mark shows the first letter of its name in upper case, passing over brackets, and a digit only when the name has no letter, as a digit reads as the count of new videos beside it.
func TestASubscriptionsMarkShowsALetterBeforeADigit(t *testing.T) {
	for name, want := range map[string]string{
		"【16集全】对国外小学生":   "集",
		"kurzgesagt":     "K",
		"  (2024) Talks": "T",
		"1984":           "1",
		"【】":             "【",
		"":               "?",
	} {
		if got := initial(name); got != want {
			t.Errorf("initial(%q) = %q, want %q", name, got, want)
		}
	}
}

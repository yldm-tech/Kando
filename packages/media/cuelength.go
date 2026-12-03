package media

import (
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"kando/packages/core"
)

// How much text a line heard may show at once, after the common subtitle norms (Netflix's Timed Text Style Guides among them): two lines a cue at most, of about 16 characters a line in Chinese, Japanese and Korean, and 42 in the languages written with spaces between words. A line whisper heard as one breath is cut into lines no longer than that, each translated on its own, so the original and its translation show together.
const (
	cueLines     = 2
	cueLineWide  = 16
	cueLineOther = 42
)

// cueLimit is how many characters a line of text may hold (cueLines of cueLineWide or cueLineOther, by the script most of its letters are in), and the fewest a piece cut from it may: a shorter piece is too short to read on its own, so the text is not cut there.
func cueLimit(text string) (limit, shortest int) {
	wide, letters := 0, 0
	for _, r := range text {
		if !unicode.IsLetter(r) {
			continue
		}
		letters++
		if wideScript(r) {
			wide++
		}
	}
	if letters > 0 && 2*wide >= letters {
		return cueLines * cueLineWide, 5
	}
	return cueLines * cueLineOther, 12
}

// wideScript reports whether r is written in a script whose characters each take the width of two Latin letters: Chinese, Japanese and Korean.
func wideScript(r rune) bool {
	return unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana, unicode.Hangul)
}

// noLineStart are the marks Japanese does not start a line with (kinsoku): the long vowel mark, the small kana and the iteration marks, which belong to the character before them.
const noLineStart = "ーぁぃぅぇぉっゃゅょゎゕゖァィゥェォッャュョヮヵヶㇰㇱㇲㇳㇴㇵㇶㇷㇸㇹㇺㇻㇼㇽㇾㇿ々〻ゝゞヽヾ゛゜"

// cuttable reports whether text may be cut between a, the character before, and b, the one after: not before a mark that ends what comes before it, as a full stop, comma or closing quote, or belongs to the character before it, nor after one that opens what follows; at a space; and next to a character or mark of Chinese or Japanese. Never inside a word of a script written with spaces.
func cuttable(a, b rune) bool {
	switch {
	case unicode.In(b, unicode.Pe, unicode.Pf, unicode.Mn, unicode.Mc), unicode.Is(unicode.Po, b) && b != '¿' && b != '¡', strings.ContainsRune(noLineStart, b):
		return false
	case unicode.In(a, unicode.Ps, unicode.Pi):
		return false
	case unicode.IsSpace(a), unicode.IsSpace(b):
		return true
	}
	return cutsAnywhere(a) || cutsAnywhere(b)
}

// cutsAnywhere reports whether r is Chinese or Japanese, or a mark that goes with them (unspaced), next to which a line may be cut. Thai, though written without spaces too, is not cut but at a space, as its words are not told apart here.
func cutsAnywhere(r rune) bool {
	return unspaced(r) && !unicode.Is(unicode.Thai, r)
}

// Where a line is cut best: where a sentence ends, else at a comma or a mark like one, else between any two words.
const (
	cutAnywhere = iota
	cutAtClause
	cutAtSentence
)

// cutKind is how good a place the end of text is to cut a line at (cutAnywhere, cutAtClause, cutAtSentence), by the mark it ends with, past any closing quote or bracket.
func cutKind(text string) int {
	text = strings.TrimRightFunc(text, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.In(r, unicode.Pe, unicode.Pf) || r == '"' || r == '\''
	})
	r, _ := utf8.DecodeLastRuneInString(text)
	switch {
	case strings.ContainsRune("。．.!?！？…‼⁇", r):
		return cutAtSentence
	case strings.ContainsRune("、，,;；:：—–", r):
		return cutAtClause
	}
	return cutAnywhere
}

// cutText is where the text that units spell, run together, is cut into lines no longer than cueLimit allows, as the index of the unit each line starts with, the first 0. A line is cut only between units, where cuttable allows: where a sentence ends or at a comma before anywhere else, into as few lines as the text needs, each as near the same length as the marks allow, and none shorter than cueLimit's shortest. Text that cannot be cut so stays one line.
func cutText(units []string) []int {
	limit, shortest := cueLimit(strings.Join(units, ""))
	return cutUnits(units, 0, len(units), limit, shortest)
}

func cutUnits(units []string, from, to, limit, shortest int) []int {
	total := textLength(strings.Join(units[from:to], ""))
	if total <= limit {
		return []int{from}
	}
	lines := (total + limit - 1) / limit
	target := total / lines
	best := -1
	var bestFits bool
	var bestKind, bestOff int
	for k := from + 1; k < to; k++ {
		before, after := strings.Join(units[from:k], ""), strings.Join(units[k:to], "")
		a, _ := utf8.DecodeLastRuneInString(before)
		b, _ := utf8.DecodeRuneInString(after)
		if before == "" || after == "" || !cuttable(a, b) {
			continue
		}
		left, right := textLength(before), textLength(after)
		if left < shortest || right < shortest {
			continue
		}
		// The first line fits, and the rest fit in the lines left.
		fits := left <= limit && right <= (lines-1)*limit
		kind, off := cutKind(before), abs(left-target)
		if best < 0 || better(fits, kind, off, bestFits, bestKind, bestOff) {
			best, bestFits, bestKind, bestOff = k, fits, kind, off
		}
	}
	if best < 0 {
		return []int{from}
	}
	return append(cutUnits(units, from, best, limit, shortest), cutUnits(units, best, to, limit, shortest)...)
}

// better reports whether a cut is better than the best so far: one that fits the lines before one that does not, then one at a better mark, then one nearer the middle.
func better(fits bool, kind, off int, bestFits bool, bestKind, bestOff int) bool {
	if fits != bestFits {
		return fits
	}
	if kind != bestKind {
		return kind > bestKind
	}
	return off < bestOff
}

// textLength is how many characters text shows, the spaces around it left out.
func textLength(text string) int {
	return utf8.RuneCountInString(strings.TrimSpace(text))
}

func abs(n int) int {
	if n < 0 {
		return -n
	}
	return n
}

// cutSegment is s cut into lines no longer than cueLimit allows (cutText), by its characters, when nothing times its words: each line's time is s's, shared out by how many characters each says.
func cutSegment(s core.Segment) []core.Segment {
	runes := []rune(s.Text)
	units := make([]string, len(runes))
	for i, r := range runes {
		units[i] = string(r)
	}
	starts := cutText(units)
	if len(starts) < 2 {
		return []core.Segment{s}
	}
	at := func(i int) time.Duration {
		return s.Start + (s.End-s.Start)*time.Duration(i)/time.Duration(len(runes))
	}
	out := make([]core.Segment, 0, len(starts))
	for n, from := range starts {
		to := len(runes)
		if n+1 < len(starts) {
			to = starts[n+1]
		}
		out = append(out, core.Segment{Start: at(from), End: at(to), Text: strings.TrimSpace(string(runes[from:to]))})
	}
	return out
}

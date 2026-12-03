package core

import (
	"slices"
	"testing"
)

func TestCueLinesFollowTheModeAndOrder(t *testing.T) {
	tr, orig := CueLine{Text: "你好"}, CueLine{Text: "hello", Original: true}
	for _, c := range []struct {
		mode, order, translation, original string
		want                               []CueLine
	}{
		{SubBilingual, SubTranslationFirst, "你好", "hello", []CueLine{tr, orig}},
		{SubBilingual, SubOriginalFirst, "你好", "hello", []CueLine{orig, tr}},
		{SubOff, SubTranslationFirst, "你好", "hello", []CueLine{tr, orig}},
		{SubTranslation, SubTranslationFirst, "你好", "hello", []CueLine{tr}},
		{SubTranslation, SubTranslationFirst, "", "hello", []CueLine{orig}},
		{SubOriginal, SubOriginalFirst, "你好", "hello", []CueLine{orig}},
		{SubOriginal, SubTranslationFirst, "你好", "", nil},
		{SubBilingual, SubTranslationFirst, "", "hello", []CueLine{orig}},
	} {
		if got := CueLines(c.mode, c.order, c.translation, c.original); !slices.Equal(got, c.want) {
			t.Errorf("CueLines(%s, %s, %q, %q) = %v, want %v", c.mode, c.order, c.translation, c.original, got, c.want)
		}
	}
}

func TestPictureLinesDimOrBlankAnUntranslatedCue(t *testing.T) {
	if got, want := PictureLines(SubTranslation, SubTranslationFirst, UntranslatedDim, "", "hello"), []CueLine{{Text: "hello", Original: true, Dim: true}}; !slices.Equal(got, want) {
		t.Errorf("dim: %v, want %v", got, want)
	}
	if got := PictureLines(SubTranslation, SubTranslationFirst, UntranslatedBlank, "", "hello"); got != nil {
		t.Errorf("blank: %v, want none", got)
	}
	if got, want := PictureLines(SubBilingual, SubTranslationFirst, UntranslatedBlank, "", "hello"), []CueLine{{Text: "hello", Original: true}}; !slices.Equal(got, want) {
		t.Errorf("bilingual keeps the original undimmed: %v, want %v", got, want)
	}
	if got, want := PictureLines(SubTranslation, SubTranslationFirst, UntranslatedBlank, "你好", "hello"), []CueLine{{Text: "你好"}}; !slices.Equal(got, want) {
		t.Errorf("translated: %v, want %v", got, want)
	}
}

func TestOneLineJoinsALinesDisplayLinesAsItsScriptWritesThem(t *testing.T) {
	for _, c := range []struct{ text, want string }{
		{"and that's pretty much all there is to\nsay", "and that's pretty much all there is to say"},
		{"All right, so here we are,\r\n  in front of the\n\nelephants ", "All right, so here we are, in front of the elephants"},
		{"这些家伙很酷的地方\n在于它们有", "这些家伙很酷的地方在于它们有"},
		{"象の鼻は、\nとても長い。", "象の鼻は、とても長い。"},
		{"好，\n我们到了", "好，我们到了"},
		{"코끼리 코는\n정말 길어요", "코끼리 코는 정말 길어요"},
		{"one line", "one line"},
		{"", ""},
	} {
		if got := OneLine(c.text); got != c.want {
			t.Errorf("OneLine(%q) = %q, want %q", c.text, got, c.want)
		}
	}
}

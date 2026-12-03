package media

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"kando/packages/core"
)

// heardFixture is the lines of a file whisper-cli 1.9.5 wrote with -ojf, recorded from speech read aloud by macOS's voices: long-ja-* the line of the report (whisper hears ヌメーレ湿原 as ヌメーレ出現), long-en-* a long English one; *-dtw with -dtw large.v3.turbo, *-tokens without.
func heardFixture(t *testing.T, name string) []decodedLine {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", "whisper", name))
	if err != nil {
		t.Fatal(err)
	}
	lines, err := parseHeard(data)
	if err != nil {
		t.Fatal(err)
	}
	return lines
}

func TestTimeLinesCutsALongJapaneseLineAtACommaByItsWords(t *testing.T) {
	c := chunk{span: span{0, sec(10)}, speech: []span{{0, sec(10)}}}
	heard := heardFixture(t, "long-ja-dtw.json")
	if len(heard) != 1 || len([]rune(heard[0].text)) != 56 {
		t.Fatalf("fixture heard as %+v", heard)
	}
	got := timeLines(heard, c, true, nil)
	// 56 characters is more than two lines of 16: cut at the comma nearest the middle, where both halves fit, each timed by its own words (と at 5.94 s, まず at 6.40 s).
	want := []core.Segment{
		{Start: 0, End: sec(6.1), Text: "この先、ヌメーレ出現の中は、霧が深く、一度この私を見失うと、"},
		{Start: sec(6.1), End: sec(10), Text: "まず二次試験会場へたどり着くことはできないでしょう。"},
	}
	if !slices.Equal(got, want) {
		t.Fatalf("lines %+v, want %+v", got, want)
	}
}

func TestTimeLinesCutsALongJapaneseLineByWhispersTokenTimesWithoutDTW(t *testing.T) {
	c := chunk{span: span{0, sec(10)}, speech: []span{{0, sec(10)}}}
	got := timeLines(heardFixture(t, "long-ja-tokens.json"), c, false, nil)
	// The cut falls where whisper's own timestamps put the comma's end and the next token's start; the line's ends stay where whisper put them.
	want := []core.Segment{
		{Start: 0, End: sec(5.97), Text: "この先、ヌメーレ出現の中は、霧が深く、一度この私を見失うと、"},
		{Start: sec(6.19), End: sec(9.84), Text: "まず二次試験会場へたどり着くことはできないでしょう。"},
	}
	if !slices.Equal(got, want) {
		t.Fatalf("lines %+v, want %+v", got, want)
	}
}

func TestTimeLinesCutsALongEnglishLineAtACommaBetweenWords(t *testing.T) {
	c := chunk{span: span{0, sec(10)}, speech: []span{{0, sec(10)}}}
	wantText := []string{
		"Once you lose sight of me in the fog of the wetlands ahead,",
		"you will almost certainly",
		"never find your way to the site of the second phase of the exam,",
		"so stay close behind me.",
	}
	for _, tc := range []struct {
		fixture   string
		wordTimes bool
		times     [][2]float64
	}{
		{"long-en-dtw.json", true, [][2]float64{{0, 2.82}, {2.82, 4.24}, {4.24, 7.72}, {7.72, 9.94}}},
		{"long-en-tokens.json", false, [][2]float64{{0, 2.74}, {2.74, 4.18}, {4.18, 7.74}, {7.74, 9.36}}},
	} {
		heard := heardFixture(t, tc.fixture)
		// whisper heard the sentence as two lines of 85 and 89 characters, each more than two lines of 42.
		if len(heard) != 2 || textLength(heard[0].text) != 85 || textLength(heard[1].text) != 89 {
			t.Fatalf("%s heard as %+v", tc.fixture, heard)
		}
		got := timeLines(heard, c, tc.wordTimes, nil)
		var want []core.Segment
		for i, text := range wantText {
			want = append(want, core.Segment{Start: sec(tc.times[i][0]), End: sec(tc.times[i][1]), Text: text})
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s: lines %+v, want %+v", tc.fixture, got, want)
		}
	}
}

func TestTimeLinesLeavesALineThatFitsAsItIs(t *testing.T) {
	c := chunk{span: span{0, sec(20)}, speech: []span{{0, sec(20)}}}
	heard := []decodedLine{words(1, 4, "Where are you going, my friend?", "Where", 1.2, " are", 1.6, " you", 2.0, " going", 2.4, ",", 2.6, " my", 2.8, " friend", 3.2, "?", 3.4)}
	if got := timeLines(heard, c, true, nil); len(got) != 1 || got[0].Text != "Where are you going, my friend?" {
		t.Fatalf("lines %+v", got)
	}
}

// cutPieces is text cut by its characters (cutText), as lines.
func cutPieces(text string) []string {
	var units []string
	for _, r := range text {
		units = append(units, string(r))
	}
	starts := cutText(units)
	var out []string
	for n, from := range starts {
		to := len(units)
		if n+1 < len(starts) {
			to = starts[n+1]
		}
		out = append(out, strings.TrimSpace(strings.Join(units[from:to], "")))
	}
	return out
}

func TestCutText(t *testing.T) {
	for _, tc := range []struct {
		name string
		text string
		want []string
	}{
		{"fits", "短い台詞です。", []string{"短い台詞です。"}},
		{
			// No mark to cut at: cut near the middle, between any two characters.
			"Japanese without marks",
			"わたしはきのうのよるおそくまでともだちといっしょにえいがをみていたのでとてもねむいです",
			[]string{"わたしはきのうのよるおそくまでともだちと", "いっしょにえいがをみていたのでとてもねむいです"},
		},
		{
			// A sentence's end is better than a comma, when both halves fit.
			"sentence end before comma",
			"今日はとても暑かったので、海に行きました。明日は雨が降るらしいので、家で映画を見ます。",
			[]string{"今日はとても暑かったので、海に行きました。", "明日は雨が降るらしいので、家で映画を見ます。"},
		},
		{
			// Without a comma, an English line is cut at a space near the middle, never inside a word.
			"English without marks",
			"the quick brown fox jumps over the lazy dog and then runs all the way back home to its mother before dark",
			[]string{"the quick brown fox jumps over the lazy dog and then", "runs all the way back home to its mother before dark"},
		},
		{
			// A comma too near the end would leave a piece too short to read, so the cut falls elsewhere.
			"no tiny tail",
			"Well I suppose we could always go back the way we came and try to find another road through the hills, ok",
			[]string{"Well I suppose we could always go back the way we came", "and try to find another road through the hills, ok"},
		},
		{
			// Korean is cut at its spaces only.
			"Korean",
			"오늘은 날씨가 정말 좋아서 친구들과 함께 공원에 가서 점심을 먹고 오랫동안 산책을 했습니다",
			[]string{"오늘은 날씨가 정말 좋아서 친구들과 함께 공원에", "가서 점심을 먹고 오랫동안 산책을 했습니다"},
		},
		{"one long word", strings.Repeat("a", 120), []string{strings.Repeat("a", 120)}},
	} {
		if got := cutPieces(tc.text); !slices.Equal(got, tc.want) {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestCutSegmentSharesTheTimeByCharacters(t *testing.T) {
	s := core.Segment{Start: sec(10), End: sec(15.6), Text: "この先、ヌメーレ湿原の中は、霧が深く、一度この私を見失うと、まず二次試験会場へたどり着くことはできないでしょう"}
	got := cutSegment(s)
	// 30 of the 55 characters before the cut.
	at := sec(10) + 5600*time.Millisecond*30/55
	want := []core.Segment{
		{Start: sec(10), End: at, Text: "この先、ヌメーレ湿原の中は、霧が深く、一度この私を見失うと、"},
		{Start: at, End: sec(15.6), Text: "まず二次試験会場へたどり着くことはできないでしょう"},
	}
	if !slices.Equal(got, want) {
		t.Fatalf("pieces %+v, want %+v", got, want)
	}
	short := core.Segment{Start: 0, End: sec(1), Text: "Hello there."}
	if got := cutSegment(short); len(got) != 1 || got[0] != short {
		t.Fatalf("pieces %+v", got)
	}
}

func TestCuttable(t *testing.T) {
	for _, tc := range []struct {
		a, b rune
		want bool
	}{
		{'の', '中', true},
		{'、', 'ま', true},
		{'e', 'で', true},
		{' ', 'w', true},
		{'d', ' ', true},
		// Inside an English or a Korean word.
		{'a', 'b', false},
		{'날', '씨', false},
		{'n', '’', false},
		// Before a mark that ends what comes before, or belongs to the character before; after one that opens what follows.
		{'と', '、', false},
		{'う', '。', false},
		{'d', ',', false},
		{'メ', 'ー', false},
		{'い', 'っ', false},
		{'「', 'あ', false},
		{'う', '」', false},
		// Thai is cut at its spaces only.
		{'ก', 'า', false},
	} {
		if got := cuttable(tc.a, tc.b); got != tc.want {
			t.Errorf("cuttable(%q, %q) = %v, want %v", tc.a, tc.b, got, tc.want)
		}
	}
}

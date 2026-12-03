package media

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"kando/packages/core"
)

// copySeriesFixture copies testdata/series, a plain folder of a series' episodes whose videos are not there but whose hidden files are, as Kando keeps them, into a folder of the test's and returns it.
func copySeriesFixture(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "Season 1")
	if err := os.CopyFS(dir, os.DirFS(filepath.Join("testdata", "series"))); err != nil {
		t.Fatal(err)
	}
	return dir
}

// The episodes of a show in a plain folder are of one series, the nearest first; a film of another show, a film in another folder and a download in a folder of its own named only by an episode's number are not, and the films a series id names are, wherever they are.
func TestSeriesFilmsAreTheEpisodesOfTheShowInTheFolder(t *testing.T) {
	p := filepath.FromSlash
	dir := "/films/Hunter/Season 1"
	job := func(video string) core.Job { return core.Job{ID: video, VideoPath: p(video)} }
	jobs := []core.Job{
		job(dir + "/S01E01 Episode 1.mkv"),
		job(dir + "/S01E04 Episode 4.mkv"),
		job(dir + "/S01E05 Episode 5.mkv"),
		job(dir + "/S01E06 Episode 6.mkv"),
		job(dir + "/Making of.mkv"),
		job("/films/Other/S01E02 Episode 2.mkv"),
		{ID: "home", VideoPath: p("/elsewhere/S01E03 Episode 3.mkv"), Home: p("/lib/S01E03 Episode 3 [abc]"), Series: "hunter"},
		job("/lib/Downloads/07 [x]/video.mp4"),
		job("/lib/Downloads/08 [y]/video.mp4"),
	}
	got := SeriesFilms(jobs[2], jobs)
	want := []string{p(dir + "/S01E05 Episode 5.mkv"), p(dir + "/S01E04 Episode 4.mkv"), p(dir + "/S01E06 Episode 6.mkv"), p(dir + "/S01E01 Episode 1.mkv")}
	if !slices.Equal(got, want) {
		t.Fatalf("SeriesFilms = %q, want %q", got, want)
	}
	// A series id joins films of other folders, by the paths their files are named after (core.Job.FileBase).
	in := jobs[2]
	in.Series = "hunter"
	if got := SeriesFilms(in, jobs); !slices.Contains(got, p("/lib/S01E03 Episode 3 [abc]/video.mkv")) {
		t.Fatalf("SeriesFilms of the series = %q", got)
	}
	// A film whose name numbers no episode, and downloads kept in folders of their own whose names name no show, have none.
	if got := SeriesFilms(jobs[4], jobs); len(got) != 0 {
		t.Fatalf("SeriesFilms of a film = %q", got)
	}
	if got := SeriesFilms(jobs[7], jobs); len(got) != 0 {
		t.Fatalf("SeriesFilms of a download = %q", got)
	}
	// A link not downloaded yet has its series' films alone.
	if got := SeriesFilms(core.Job{ID: "link"}, jobs); got != nil {
		t.Fatalf("SeriesFilms of a link = %q", got)
	}
}

// The names a series says are those its episodes were suggested and kept, those more of them say first, but for those dismissed in any of them.
func TestSeriesNamesAreWhatTheEpisodesWereSuggested(t *testing.T) {
	dir := copySeriesFixture(t)
	films := []string{filepath.Join(dir, "S01E04 Episode 4.mkv"), filepath.Join(dir, "S01E03 Episode 3.mkv"), filepath.Join(dir, "S01E06 Episode 6.mkv")}
	got := SeriesNames(films)
	// キルア is suggested in both files there are, ハンター試験 kept by episode 3 and suggested in episode 4; トンパ in episode 4 alone, ヌメーレ湿原 in episode 3 alone; 試験管 was dismissed in episode 3, so episode 4's suggestion of it is not given; episode 6 has no files.
	want := []string{"キルア", "ハンター試験", "トンパ", "ヌメーレ湿原"}
	if !slices.Equal(got, want) {
		t.Fatalf("SeriesNames = %q, want %q", got, want)
	}
	if got := SeriesNames(nil); len(got) != 0 {
		t.Fatalf("SeriesNames of none = %q", got)
	}
}

// whisper is given the user's hints first, then the film's glossary, then its series' names, each once, and no glossary pack's terms; the prompt stays within whisperPromptTokens, a name that does not fit left out and a shorter one after it given.
func TestHearingWordsAreTheHintsThenTheFilmsNames(t *testing.T) {
	tools := Tools{WhisperHints: "Kando\nキルア"}
	ctx := WithGlossary(context.Background(), []core.Term{
		{Source: "ゴン", Target: "小杰", Scope: core.ScopeFilm},
		{Source: "sushi", Target: "寿司", Origin: core.OriginPack},
		{Source: "レオリオ", Target: "雷欧力", Scope: core.ScopeGlobal},
	})
	ctx = WithSeriesNames(ctx, []string{"キルア", "トンパ", "ゴン"})
	if got, want := tools.hearingWords(ctx), []string{"Kando", "キルア", "ゴン", "レオリオ", "トンパ"}; !slices.Equal(got, want) {
		t.Fatalf("hearingWords = %q, want %q", got, want)
	}
	if got := tools.hearingWords(context.Background()); !slices.Equal(got, []string{"Kando", "キルア"}) {
		t.Fatalf("hearingWords without names = %q", got)
	}

	var many []string
	for i := range 200 {
		many = append(many, strings.Repeat("ア", 3+i%3)+string(rune('A'+i%26)))
	}
	long := strings.Repeat("長", whisperPromptTokens) // a name too long to fit
	words := Tools{WhisperHints: "Kando"}.hearingWords(WithSeriesNames(context.Background(), append([]string{long}, many...)))
	if words[0] != "Kando" || slices.Contains(words, long) || len(words) < 10 {
		t.Fatalf("hearingWords = %q", words)
	}
	if tokens := promptTokens(strings.Join(words, ", ")); tokens > whisperPromptTokens {
		t.Fatalf("the prompt takes %d tokens, over %d", tokens, whisperPromptTokens)
	}
	// The hints alone past the bound are given whole, and no name.
	hints := strings.Repeat("長い名前,", whisperPromptTokens/4)
	if got := (Tools{WhisperHints: hints}).hearingWords(WithSeriesNames(context.Background(), []string{"キルア"})); len(got) != whisperPromptTokens/4 || slices.Contains(got, "キルア") {
		t.Fatalf("hearingWords past the bound = %d words", len(got))
	}
}

// A line that only says three or more of the prompt's words again is what whisper says over music or silence, not the film; fewer, or other words with them, are said.
func TestPromptEchoIsThePromptSaidAgain(t *testing.T) {
	words := []string{"Kando", "ハンター", "ハンター試験", "キルア", "トンパ"}
	for _, tc := range []struct {
		text string
		want bool
	}{
		{"キルア、トンパ、ハンター試験", true},
		{"Kando, キルア, ハンター。", true},
		{"キルア！トンパ！", false},
		{"キルア、トンパ、ハンター試験だ", false},
		{"ハンター試験に受かる", false},
		{"", false},
	} {
		if got := promptEcho(tc.text, words); got != tc.want {
			t.Errorf("promptEcho(%q) = %v, want %v", tc.text, got, tc.want)
		}
	}
	if promptEcho("キルア、トンパ、ゴン", []string{"キルア", "トンパ"}) {
		t.Error("a prompt of two words is echoed")
	}
}

// A film is heard with its names: the chunks of its speech are heard with the user's hints, its glossary and its series' names (--prompt), while the speech is found and the language told with the hints alone; its lines come with their marks written full width, and a line that only says the prompt again is left out.
func TestHearGivesWhisperTheFilmsNames(t *testing.T) {
	ctx := WithSeriesNames(WithGlossary(context.Background(), []core.Term{{Source: "ゴン", Target: "小杰"}}), []string{"キルア", "トンパ"})
	hear := func(says string) ([]string, []string) {
		t.Helper()
		dir := t.TempDir()
		args := filepath.Join(dir, "args")
		tools := speechTools(t, fakeTool{Speech: [][2]float64{{3, 5}}, Told: []string{"ja"}, Says: says, Args: args})
		tools.WhisperHints = "Kando"
		if err := os.MkdirAll(filepath.Dir(tools.WhisperModel), 0o755); err != nil {
			t.Fatal(err)
		}
		var lines []string
		if _, err := tools.Hear(ctx, filepath.Join(dir, "film.mkv"), 0, 30*time.Second, func(s core.Segment) { lines = append(lines, s.Text) }); err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(args)
		if err != nil {
			t.Fatal(err)
		}
		return lines, strings.Split(strings.TrimSpace(string(data)), "\n")
	}
	lines, args := hear("行くぞ、キルア!")
	if prompt, _ := argAfterIn(args, "--prompt"); prompt != "Kando, ゴン, キルア, トンパ" {
		t.Fatalf("the chunks were heard with --prompt %q (%q)", prompt, args)
	}
	if !slices.Equal(lines, []string{"行くぞ、キルア！"}) {
		t.Fatalf("heard %q", lines)
	}
	if lines, _ := hear("ゴン、キルア、トンパ"); len(lines) != 0 {
		t.Fatalf("the prompt said again was heard: %q", lines)
	}
	// Finding the speech and telling the language are given the hints alone, as is what whisper says where no one speaks (noVoiceKey).
	tools := Tools{WhisperModel: "m.bin", WhisperThreads: 1, WhisperHints: "Kando"}
	if got := strings.Join(tools.whisperBase("auto", WhisperPrompt(tools.WhisperHints)), " "); got != "-m m.bin -t 1 -l auto --prompt Kando" {
		t.Fatalf("whisperBase = %q", got)
	}
}

// Proofreading is told the film's glossary, then its series' names, then the glossary packs' terms; the translation is told the glossary alone, never the series' names.
func TestSeriesNamesAreForProofreadingNotTranslation(t *testing.T) {
	srv, seen := fakeChat(t, upper)
	tr := ChatTranslator{BaseURL: srv.URL + "/v1", APIKey: "secret", Model: "m"}
	ctx := WithGlossary(context.Background(), []core.Term{
		{Source: "sushi", Target: "寿司", Origin: core.OriginPack},
		{Source: "Gon", Target: "小杰", Scope: core.ScopeFilm},
	})
	ctx = WithSeriesNames(ctx, []string{"Killua", "gon"})
	if _, err := tr.Translate(ctx, []core.Segment{{Text: "Gon and Killua eat sushi."}}, "简体中文"); err != nil {
		t.Fatal(err)
	}
	if system := (*seen)[0].Messages[0].Content; !strings.Contains(system, "小杰") || strings.Contains(system, "Killua") {
		t.Fatalf("the translation's instruction:\n%s", system)
	}
	var prompts []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req chatRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		prompts = append(prompts, req.Messages[0].Content)
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]string{"role": "assistant", "content": "[]"}}}})
	}))
	defer server.Close()
	if _, err := (ChatTranslator{BaseURL: server.URL, Model: "m"}).Proofread(ctx, []core.Segment{{Text: "Gon and Kilua eat sushi."}}, "Hunter"); err != nil {
		t.Fatal(err)
	}
	if len(prompts) != 1 || !strings.HasSuffix(prompts[0], `["Gon","Killua","sushi"]`) {
		t.Fatalf("the proofreading's instruction:\n%s", prompts)
	}
}

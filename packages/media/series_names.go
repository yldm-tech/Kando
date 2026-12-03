package media

import (
	"cmp"
	"path/filepath"
	"slices"
	"strings"

	"kando/packages/core"
)

// The names a series says: a film of a series kept in a plain folder has no glossary of its series (core.Job.Series), and its user's glossary is often empty, but each of its episodes translated before was suggested the names and terms it says (SuggestionsPath), and kept those the user added (TermsPath). The next episode is heard and proofread with them (WithSeriesNames, SeriesNames), so the speech recognition spells a name as the episodes before found it, rather than as words that sound alike. They are hints alone: the translation is not given them.

// seriesFilmsMax bounds how many films of a series SeriesFilms names, the nearest episodes first, so a long series does not have hundreds of files read as each of its jobs starts.
const seriesFilmsMax = 100

// SeriesFilms are the films of jobs that are of job's series, by the paths their own files are named after (core.Job.FileBase), the episodes nearest job's first: those of its series (core.Job.Series), and those whose videos are in the folder of job's and whose names number them as episodes (core.EpisodeNumber) of the same show as job's (core.EpisodeOf), its name or none. A video in a folder of its own, named video.<ext> as a library keeps a download, is in the folder that folder is in, with every other download, so it is of job's series by its folder only when its name names job's show. job's own film is among them when jobs holds it, as a film made again is heard with what it was suggested before. A job without a video yet, of a link, has those of its series alone.
func SeriesFilms(job core.Job, jobs []core.Job) []string {
	if job.VideoPath == "" && job.Series == "" {
		return nil
	}
	var own seriesEpisode
	if job.VideoPath != "" {
		own = seriesEpisodeOf(job.VideoPath)
	}
	type film struct {
		base     string
		distance int
	}
	var films []film
	seen := map[string]bool{}
	for _, j := range jobs {
		if j.VideoPath == "" {
			continue
		}
		base := filepath.Clean(j.FileBase())
		if seen[base] {
			continue
		}
		other := seriesEpisodeOf(j.VideoPath)
		sameSeries := job.Series != "" && j.Series == job.Series
		if !sameSeries && !own.sameShow(other) {
			continue
		}
		seen[base] = true
		distance := 1 << 30
		if own.numbered && other.numbered {
			distance = abs(own.order() - other.order())
		}
		films = append(films, film{base, distance})
	}
	slices.SortStableFunc(films, func(a, b film) int { return cmp.Compare(a.distance, b.distance) })
	out := make([]string, 0, min(len(films), seriesFilmsMax))
	for _, f := range films[:min(len(films), seriesFilmsMax)] {
		out = append(out, f.base)
	}
	return out
}

// seriesEpisode is what SeriesFilms reads of a video: the folder it is in, the show and episode its name numbers it as, and whether it is named video.<ext> in a folder of its own.
type seriesEpisode struct {
	folder          string
	show            string
	season, episode int
	numbered, alone bool
}

func seriesEpisodeOf(video string) seriesEpisode {
	dir := filepath.Dir(filepath.Clean(video))
	name := strings.TrimSuffix(filepath.Base(video), filepath.Ext(video))
	e := seriesEpisode{folder: dir}
	if name == "video" {
		e.alone, name, e.folder = true, filepath.Base(dir), filepath.Dir(dir)
	}
	e.season, e.episode, e.numbered = core.EpisodeNumber(name)
	if _, key, ok := core.EpisodeOf(name); ok {
		e.show = key
	}
	return e
}

// sameShow reports whether e and o are episodes of the same show in the same folder (SeriesFilms).
func (e seriesEpisode) sameShow(o seriesEpisode) bool {
	if !e.numbered || !o.numbered || e.folder != o.folder || e.show != o.show {
		return false
	}
	return e.show != "" || (!e.alone && !o.alone)
}

// order is where e is among its show's episodes.
func (e seriesEpisode) order() int { return e.season*10000 + e.episode }

// seriesNamesMax bounds how many names SeriesNames gives.
const seriesNamesMax = 60

// SeriesNames are the names and terms films, the films of a series by the paths their own files are named after (SeriesFilms), say, as their lines write them: the sources of the terms each was suggested (SuggestionsPath) and each kept as its own (TermsPath), each once whatever its case, but for those the user dismissed in any of them. Those more of the films say come first, then those of the films named first; seriesNamesMax at most. A file that cannot be read gives none.
func SeriesNames(films []string) []string {
	type name struct {
		source string
		films  int
	}
	var names []name
	at := map[string]int{}
	dismissed := map[string]bool{}
	for _, base := range films {
		suggested, _ := LoadSuggestions(SuggestionsPath(base))
		kept, _ := LoadTerms(TermsPath(base))
		for _, d := range suggested.Dismissed {
			dismissed[seriesNameKey(d)] = true
		}
		inFilm := map[string]bool{}
		for _, t := range slices.Concat(kept, suggested.Terms) {
			source := strings.TrimSpace(t.Source)
			key := seriesNameKey(source)
			if source == "" || inFilm[key] {
				continue
			}
			inFilm[key] = true
			if i, ok := at[key]; ok {
				names[i].films++
				continue
			}
			at[key] = len(names)
			names = append(names, name{source, 1})
		}
	}
	slices.SortStableFunc(names, func(a, b name) int { return cmp.Compare(b.films, a.films) })
	var out []string
	for _, n := range names {
		if len(out) == seriesNamesMax {
			break
		}
		if !dismissed[seriesNameKey(n.source)] {
			out = append(out, n.source)
		}
	}
	return out
}

// seriesNameKey is source as SeriesNames tells names apart: whatever its case and the spaces around it, as core.SameTerm.
func seriesNameKey(source string) string { return strings.ToLower(strings.TrimSpace(source)) }

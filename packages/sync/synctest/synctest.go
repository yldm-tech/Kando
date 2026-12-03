// Package synctest is a stand-in for Kando's phone sync server on loopback, speaking protocols v1 and v2 (package sync) from memory, for the phone's tests: it pairs with the code it offers, lists its libraries and films, and serves their subtitles, posters and videos by ranges with an ETag. A video can be made to stall partway (Stall), as a network that drops does, so a download's pause and resume can be tested. Over v2 it takes the links a phone sends into a queue of its own, which the test moves along (jobs.go), and keeps each library's learning state in a ledger, which the test changes as the desktop would (state.go), and its subscriptions, which the test sets as the desktop's checks would (subscriptions.go), and does what phones ask of its films (films.go).
package synctest

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"slices"
	gosync "sync"
	"sync/atomic"
	"testing"
	"time"

	"kando/packages/sync"
)

// Film is a film the desktop serves: what it lists (sync.Film, whose VideoSize and Poster it fills in), the library it is in, and its files.
type Film struct {
	sync.Film
	Library string
	Video   []byte
	// ContentType is the video's type, video/mp4 when "".
	ContentType string
	// Poster is the poster's JPEG bytes, none when nil.
	Poster []byte
	Cues   []sync.Cue
	// Plays is what Video is of a film being made (sync.Film.Making, sync.FilmWatching.Plays): its video, a link's sound, or "" while nothing of it plays yet, when the video's address answers not found.
	Plays string
	// NoETag serves the video named by its Last-Modified date alone, with no ETag, as a desktop serves a film it keeps on a NAS or a storage location over SMB or SFTP (remotefs.Handler).
	NoETag bool
}

// Desktop is the stand-in server. Its methods may be called from any goroutine.
type Desktop struct {
	// Addr is where it listens on loopback, and Fingerprint its certificate's (sync.Fingerprint).
	Addr        netip.AddrPort
	Fingerprint []byte
	// Name is the desktop's name, as a pairing answers it.
	Name string

	srv    *httptest.Server
	mu     gosync.Mutex
	code   string
	used   bool
	tries  int
	tokens map[string]bool
	// names are the paired devices' names by token, which v2's calls name the caller by.
	names map[string]string
	// installs are the install IDs pairings sent (sync.PairRequest.Install), in order, "" for one that sent none; paired are the token and device ID each install ID last paired with, which a pairing with the same one replaces, as Kando does.
	installs []string
	paired   map[string][2]string
	queue    queue
	// ledgers are the libraries' learning state, by library ID (state.go).
	ledgers map[string]*sync.Ledger
	// target is the language the desktop translates into, context whether its translation sends the lines before a batch, and service and model the AI service it translates with (settings.go).
	target         string
	context        bool
	service, model string
	// refuse, putHeld and puts are how the learning state's puts are answered and how many were (state.go).
	refuse  func(sync.Record) bool
	putHeld chan struct{}
	puts    int
	// study is the lookups and explanations (study.go), relay the storage relay (relay.go).
	study study
	relay relay
	// subs are the subscriptions (subscriptions.go).
	subs subscriptions
	// gloss are the films' glossaries (glossary.go).
	gloss glossaries
	// ops are what phones asked of its films (films.go).
	ops filmOps
	// marks are its films' word marks (marks.go).
	marks marks
	// watch is what phones said of the films being made they watch (making.go).
	watch watching
	// locks holds password-protected libraries and per-device unlock state (libraries.go).
	locks locks
	desk  *sync.Desk
	libs  []sync.Library
	films []Film
	stall int64
	// videoHeld holds the video answers before their first byte (HoldVideos).
	videoHeld chan struct{}
	held      chan struct{}
	// holding counts the libraries answers waiting on held (HeldLibraries).
	holding int
	// pairHeld holds the pairing answers (HoldPairing).
	pairHeld chan struct{}
	// off hangs up on every connection, as a computer asleep or with Phone Sync off (SetOff).
	off bool
	// host is the name on the local network hello tells, "" for none (SetHost).
	host string
	// lost are the films, by ID, whose files it no longer has while it lists them (LoseFiles).
	lost map[string]bool
	// silent keeps every connection open but carries nothing on it (SetSilent); conns are the connections accepted, which silenced stay so.
	silent  bool
	conns   []*silentConn
	ranges  []string
	modTime time.Time
	// trace is what the phone asked of the desktop and when, from born (Trace).
	trace []string
	born  time.Time
}

// Trace is every request the desktop took, and every call's op, each with the milliseconds since the desktop started at which it began and, for a request, ended: a test that waits in vain for one prints it.
func (d *Desktop) Trace() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return slices.Clone(d.trace)
}

// note adds what to the trace, with the time.
func (d *Desktop) note(what string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.trace = append(d.trace, fmt.Sprintf("%6dms %s", time.Since(d.born).Milliseconds(), what))
}

// New starts a desktop named name on loopback, closed when the test ends. It offers no code until Offer. Every desktop New starts has httptest's certificate, so the same fingerprint: a phone takes two of them for one computer; NewOwn starts another beside it.
func New(t testing.TB, name string) *Desktop {
	t.Helper()
	return start(t, name, nil)
}

// NewOwn is New with a certificate of the desktop's own, so its fingerprint is not that of any other desktop, as a second computer paired with the same phone.
func NewOwn(t testing.TB, name string) *Desktop {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 62))
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{SerialNumber: serial, NotBefore: time.Unix(1_600_000_000, 0), NotAfter: time.Unix(4_000_000_000, 0),
		IPAddresses: []net.IP{net.IPv4(127, 0, 0, 1), net.IPv6loopback}, KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	return start(t, name, &tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key})
}

// start starts a desktop named name serving cert, httptest's own when nil.
func start(t testing.TB, name string, cert *tls.Certificate) *Desktop {
	t.Helper()
	d := &Desktop{Name: name, tokens: map[string]bool{}, names: map[string]string{}, modTime: time.Unix(1_700_000_000, 0), target: "zh-Hans", context: true}
	d.queue.receive = sync.ReceiveQueue
	d.desk = &sync.Desk{Service: jobService{d}, State: stateService{d}, Settings: settingsService{d}, Study: studyService{d}, Subscriptions: subscriptionService{d}, Glossary: glossaryService{d}, Films: filmService{d}, Marks: markService{d}, Watch: watchService{d}, Libraries: libraryService{d}, Journal: sync.NewJournal(), Desktop: name, Reach: d.reach}
	mux := http.NewServeMux()
	mux.HandleFunc("POST "+sync.PathPair, d.pair)
	mux.HandleFunc("GET "+sync.PathLibraries, d.authed(d.libraries))
	mux.HandleFunc("GET "+sync.PathFilms, d.authed(d.filmList))
	mux.HandleFunc("GET "+sync.PathSubtitles, d.authed(d.subtitles))
	mux.HandleFunc("GET "+sync.PathPoster, d.authed(d.poster))
	mux.HandleFunc("GET "+sync.PathVideo, d.authed(d.video))
	mux.HandleFunc("POST "+sync.PathCall, d.authed(d.call))
	d.born = time.Now()
	d.srv = httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		what := r.Method + " " + r.URL.Path
		d.note(what)
		defer d.note("end " + what)
		mux.ServeHTTP(w, r)
	}))
	d.srv.Listener = offListener{d.srv.Listener, d}
	// A phone reading the certificate alone (sync.FetchFingerprint) hangs up after the handshake, which the server would log as an error.
	d.srv.Config.ErrorLog = log.New(io.Discard, "", 0)
	if cert != nil {
		d.srv.TLS = &tls.Config{Certificates: []tls.Certificate{*cert}}
	}
	d.srv.StartTLS()
	t.Cleanup(d.srv.Close)
	// A silenced connection carries no hang-up either, so it is closed here for the server to close.
	t.Cleanup(d.hangUp)
	u, err := url.Parse(d.srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	d.Addr = netip.MustParseAddrPort(u.Host)
	d.Fingerprint = sync.Fingerprint(d.srv.Certificate().Raw)
	return d
}

// Offer offers code for pairing, as Settings › Phone Sync shows a new one: good for one pairing and sync.CodeTries wrong tries.
func (d *Desktop) Offer(code string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.code, d.used, d.tries = code, false, 0
}

// AddLibrary adds a library with no films yet.
func (d *Desktop) AddLibrary(id, name string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.libs = append(d.libs, sync.Library{ID: id, Name: name})
}

// RemoveLibrary takes library id off the list, as a library locked on the desktop is: its films and its learning state stay, and AddLibrary brings it back.
func (d *Desktop) RemoveLibrary(id string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.libs = slices.DeleteFunc(d.libs, func(l sync.Library) bool { return l.ID == id })
}

// AddFilm adds f to its library. A film that keeps no video (sync.Film.SubtitlesOnly) has none to serve, and is listed only to a phone that asks for such films (sync.WithSubtitlesOnly); so is one being made (sync.Film.Making, sync.WithMaking), which plays what Plays says of it.
func (d *Desktop) AddFilm(f Film) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if f.SubtitlesOnly {
		f.Video = nil
	}
	f.VideoSize = int64(len(f.Video))
	if f.Poster != nil {
		f.Film.Poster = sync.PosterPath(f.ID)
	}
	if f.ContentType == "" {
		f.ContentType = "video/mp4"
	}
	d.films = append(d.films, f)
	for i := range d.libs {
		if d.libs[i].ID == f.Library && !f.SubtitlesOnly && !f.Making {
			d.libs[i].Films++
		}
	}
}

// ListFilm lists film id as change has it, as the desktop lists a film otherwise for a change no job made (its work, whether it was watched), and tells the phones waiting for events to list the films of its library again (sync.EventFilms).
func (d *Desktop) ListFilm(id string, change func(*sync.Film)) {
	d.mu.Lock()
	defer d.mu.Unlock()
	for i := range d.films {
		if d.films[i].ID == id {
			change(&d.films[i].Film)
			d.desk.Journal.PublishFilms(d.films[i].Library)
		}
	}
}

// ReplaceVideo gives film id another video, whose ETag differs from the one before; a film that kept no video keeps this one from now on, as once the desktop downloaded it, and says it changed.
func (d *Desktop) ReplaceVideo(id string, video []byte) {
	d.mu.Lock()
	defer d.mu.Unlock()
	for i := range d.films {
		f := &d.films[i]
		if f.ID != id {
			continue
		}
		if f.SubtitlesOnly {
			f.SubtitlesOnly = false
			f.Updated = f.Updated.Add(time.Second)
			for j := range d.libs {
				if d.libs[j].ID == f.Library {
					d.libs[j].Films++
				}
			}
		}
		f.Video, f.VideoSize = video, int64(len(video))
	}
}

// RemoveFilm takes film id off its library and the jobs that made it off the queue, as the desktop's `kando remove` of a done job does, and tells the phones waiting for events that those jobs are gone (sync.EventJobGone), which is all the desktop tells of it: no sync.EventFilms. A relay sharing the films lists it until ShareFilms again.
func (d *Desktop) RemoveFilm(id string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, f := range d.films {
		if f.ID != id {
			continue
		}
		for i := range d.libs {
			if d.libs[i].ID == f.Library && !f.SubtitlesOnly && !f.Making {
				d.libs[i].Films--
			}
		}
	}
	d.films = slices.DeleteFunc(d.films, func(f Film) bool { return f.ID == id })
	d.queue.jobs = slices.DeleteFunc(d.queue.jobs, func(j sync.Job) bool { return j.ID == id || j.Film == id })
	d.desk.Journal.PublishJobs(d.queue.jobs)
}

// LoseFiles has the desktop go on listing film id but answer 404 for its subtitles, poster and video, as a computer whose files of the film are gone from its disk while its library still lists it.
func (d *Desktop) LoseFiles(id string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.lost == nil {
		d.lost = map[string]bool{}
	}
	d.lost[id] = true
}

// Stall makes each video answer begun from now on send after bytes, then wait until the phone gives up on it, as a network that drops does; 0 sends them whole.
func (d *Desktop) Stall(after int64) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.stall = after
}

// HoldVideos makes each video answer begun from now on wait before it sends anything, its headers too, until release is called or the phone gives up on it, as a desktop slow to start serving a large file does.
func (d *Desktop) HoldVideos() (release func()) {
	held := make(chan struct{})
	d.mu.Lock()
	d.videoHeld = held
	d.mu.Unlock()
	var once gosync.Once
	return func() {
		once.Do(func() {
			d.mu.Lock()
			if d.videoHeld == held {
				d.videoHeld = nil
			}
			d.mu.Unlock()
			close(held)
		})
	}
}

// Hold makes each libraries answer begun from now on wait until release is called or the phone gives up on it, as a desktop slow to answer does.
func (d *Desktop) Hold() (release func()) {
	held := make(chan struct{})
	d.mu.Lock()
	d.held = held
	d.mu.Unlock()
	var once gosync.Once
	return func() {
		once.Do(func() {
			d.mu.Lock()
			if d.held == held {
				d.held = nil
			}
			d.mu.Unlock()
			close(held)
		})
	}
}

// HeldLibraries is how many libraries answers wait on Hold now.
func (d *Desktop) HeldLibraries() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.holding
}

// HoldPairing makes each pairing answer begun from now on wait, before the desktop takes the code, until release is called or the phone gives up on it, as a desktop slow to answer does.
func (d *Desktop) HoldPairing() (release func()) {
	held := make(chan struct{})
	d.mu.Lock()
	d.pairHeld = held
	d.mu.Unlock()
	var once gosync.Once
	return func() {
		once.Do(func() {
			d.mu.Lock()
			if d.pairHeld == held {
				d.pairHeld = nil
			}
			d.mu.Unlock()
			close(held)
		})
	}
}

// Ranges are the video requests' Range headers, oldest first, each with its If-Range after a space when it had one.
func (d *Desktop) Ranges() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return slices.Clone(d.ranges)
}

// Paired is how many devices hold a token.
func (d *Desktop) Paired() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return len(d.tokens)
}

// SetHost has hello tell host as the desktop's name on the local network (sync.Hello.Host), "" for none, as it tells Addr as where it listens.
func (d *Desktop) SetHost(host string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.host = host
}

// reach is what hello tells of where the desktop is (sync.Desk.Reach).
func (d *Desktop) reach() (string, []netip.AddrPort) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.host, []netip.AddrPort{d.Addr}
}

// SetOff drops every request from now on while off, as a computer asleep or with Phone Sync off does, and answers them again once it is back on, at the same address and with the same tokens, which Close cannot.
func (d *Desktop) SetOff(off bool) {
	d.mu.Lock()
	d.off = off
	d.mu.Unlock()
	if off {
		d.srv.CloseClientConnections()
	}
}

// SetSilent has the desktop stop answering without hanging up while silent, as a computer gone off the network does, or one quit and started again while the phone slept: the connections the phone has open to it stay open but carry nothing either way, and so do those it opens meanwhile. Once it answers again, the connections opened from then on work; those silenced stay silent, half-open, as the phone's connections to a computer that restarted are.
func (d *Desktop) SetSilent(silent bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.silent = silent
	if silent {
		for _, c := range d.conns {
			c.dead.Store(true)
		}
	}
}

// hangUp closes every connection the desktop accepted.
func (d *Desktop) hangUp() {
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, c := range d.conns {
		c.Conn.Close()
	}
}

// offListener hangs up on the connections it accepts while its desktop is off, before the TLS handshake, so a phone's request fails as one to a computer that is not there does; while its desktop is silent (SetSilent), the connections it accepts carry nothing.
type offListener struct {
	net.Listener
	d *Desktop
}

func (l offListener) Accept() (net.Conn, error) {
	for {
		c, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}
		l.d.mu.Lock()
		off := l.d.off
		var sc *silentConn
		if !off {
			sc = &silentConn{Conn: c}
			sc.dead.Store(l.d.silent)
			l.d.conns = slices.DeleteFunc(l.d.conns, func(c *silentConn) bool { return c.closed.Load() })
			l.d.conns = append(l.d.conns, sc)
		}
		l.d.mu.Unlock()
		if !off {
			return sc, nil
		}
		c.Close()
	}
}

// silentConn is a connection that, once dead, drops what it reads and what it is given to write, as a connection to a computer gone is to the phone.
type silentConn struct {
	net.Conn
	dead, closed atomic.Bool
}

func (c *silentConn) Read(p []byte) (int, error) {
	for {
		n, err := c.Conn.Read(p)
		if err != nil || !c.dead.Load() {
			return n, err
		}
	}
}

func (c *silentConn) Write(p []byte) (int, error) {
	if c.dead.Load() {
		return len(p), nil
	}
	return c.Conn.Write(p)
}

func (c *silentConn) Close() error {
	c.closed.Store(true)
	return c.Conn.Close()
}

// Close stops the desktop, as one turned off or with Phone Sync off: nothing listens at Addr after it.
func (d *Desktop) Close() { d.srv.Close() }

// RevokeAll revokes every device's token, as Settings › Phone Sync's Revoke does.
func (d *Desktop) RevokeAll() {
	d.mu.Lock()
	defer d.mu.Unlock()
	clear(d.tokens)
}

func (d *Desktop) pair(w http.ResponseWriter, r *http.Request) {
	var req sync.PairRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		fail(w, http.StatusBadRequest, sync.CodeInvalid)
		return
	}
	d.mu.Lock()
	held := d.pairHeld
	d.mu.Unlock()
	if held != nil {
		select {
		case <-held:
		case <-r.Context().Done():
			return
		}
	}
	resp, code := d.tryPair(req)
	if code != "" {
		fail(w, sync.StatusOf(code), code)
		return
	}
	writeJSON(w, resp)
}

// tryPair pairs the device of req with the code on offer, good for one pairing and sync.CodeTries wrong tries: its token, or the protocol's error code.
func (d *Desktop) tryPair(req sync.PairRequest) (sync.PairResponse, string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	switch {
	case d.code == "":
		return sync.PairResponse{}, sync.CodeNoCode
	case d.used:
		return sync.PairResponse{}, sync.CodeCodeUsed
	case d.tries >= sync.CodeTries:
		return sync.PairResponse{}, sync.CodeCodeExpired
	case req.Code != d.code:
		d.tries++
		return sync.PairResponse{}, sync.CodeWrongCode
	}
	d.used = true
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	token := hex.EncodeToString(b)
	d.tokens[token] = true
	d.names[token] = req.Device
	resp := sync.PairResponse{Token: token, DeviceID: "dev-" + token[:6], Desktop: d.Name}
	d.installs = append(d.installs, req.Install)
	if req.Install != "" {
		if old, ok := d.paired[req.Install]; ok {
			delete(d.tokens, old[0])
			resp.Replaces = []string{old[1]}
		}
		if d.paired == nil {
			d.paired = map[string][2]string{}
		}
		d.paired[req.Install] = [2]string{token, resp.DeviceID}
	}
	return resp, ""
}

// Installs are the install IDs the pairings sent, in order, "" for one that sent none.
func (d *Desktop) Installs() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return slices.Clone(d.installs)
}

func (d *Desktop) authed(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		token, ok := bytes.CutPrefix([]byte(r.Header.Get("Authorization")), []byte("Bearer "))
		d.mu.Lock()
		known := ok && d.tokens[string(token)]
		d.mu.Unlock()
		if !known {
			fail(w, http.StatusUnauthorized, sync.CodeUnauthorized)
			return
		}
		next(w, r)
	}
}

func (d *Desktop) libraries(w http.ResponseWriter, r *http.Request) {
	d.mu.Lock()
	held := d.held
	if held != nil {
		d.holding++
	}
	d.mu.Unlock()
	if held != nil {
		select {
		case <-held:
		case <-r.Context().Done():
		}
		d.mu.Lock()
		d.holding--
		d.mu.Unlock()
		if r.Context().Err() != nil {
			return
		}
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	dev := requestDeviceID(r)
	withLocked := sync.AsksWith(r.URL.Query().Get(sync.QueryWith), sync.WithLocked)
	out := make([]sync.Library, 0, len(d.libs))
	for _, lib := range d.libs {
		locked := d.libLockedLocked(lib.ID, dev)
		if locked {
			if !withLocked {
				continue
			}
			out = append(out, sync.Library{ID: lib.ID, Name: lib.Name, Locked: true, HasPassword: true})
			continue
		}
		if withLocked && d.libHasPasswordLocked(lib.ID) {
			lib.HasPassword = true
		}
		out = append(out, lib)
	}
	writeJSON(w, sync.Libraries{Libraries: out})
}

func (d *Desktop) filmList(w http.ResponseWriter, r *http.Request) {
	d.mu.Lock()
	defer d.mu.Unlock()
	libID := r.PathValue("lib")
	if !slices.ContainsFunc(d.libs, func(l sync.Library) bool { return l.ID == libID }) || d.libLockedLocked(libID, requestDeviceID(r)) {
		fail(w, http.StatusNotFound, sync.CodeNotFound)
		return
	}
	out := sync.Films{Films: []sync.Film{}}
	with := r.URL.Query().Get(sync.QueryWith)
	subtitlesOnly, sound, making := sync.AsksWith(with, sync.WithSubtitlesOnly), sync.AsksWith(with, sync.WithSound), sync.AsksWith(with, sync.WithMaking)
	for _, f := range d.films {
		if f.Library == r.PathValue("lib") && (subtitlesOnly || !f.SubtitlesOnly) && (sound || !f.Sound) && (making || !f.Making) {
			out.Films = append(out.Films, f.Film)
		}
	}
	writeJSON(w, out)
}

// film is film {id} of the request, false after answering 404.
func (d *Desktop) film(w http.ResponseWriter, r *http.Request) (Film, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	dev := requestDeviceID(r)
	for _, f := range d.films {
		if f.ID == r.PathValue("id") && !d.libLockedLocked(f.Library, dev) && !d.lost[f.ID] {
			return f, true
		}
	}
	fail(w, http.StatusNotFound, sync.CodeNotFound)
	return Film{}, false
}

func (d *Desktop) subtitles(w http.ResponseWriter, r *http.Request) {
	if f, ok := d.film(w, r); ok {
		writeJSON(w, sync.Subtitles{Cues: append([]sync.Cue{}, f.Cues...)})
	}
}

func (d *Desktop) poster(w http.ResponseWriter, r *http.Request) {
	f, ok := d.film(w, r)
	if !ok {
		return
	}
	if f.Poster == nil {
		fail(w, http.StatusNotFound, sync.CodeNotFound)
		return
	}
	w.Header().Set("Content-Type", "image/jpeg")
	_, _ = w.Write(f.Poster)
}

func (d *Desktop) video(w http.ResponseWriter, r *http.Request) {
	f, ok := d.film(w, r)
	if !ok {
		return
	}
	if f.SubtitlesOnly || f.Making && f.Plays == "" {
		fail(w, http.StatusNotFound, sync.CodeNotFound)
		return
	}
	d.mu.Lock()
	rec := r.Header.Get("Range")
	if ir := r.Header.Get("If-Range"); ir != "" {
		rec += " " + ir
	}
	d.ranges = append(d.ranges, rec)
	stall, mod, held := d.stall, d.modTime, d.videoHeld
	d.mu.Unlock()
	if held != nil {
		d.note("video held " + rec)
		select {
		case <-held:
			d.note("video released " + rec)
		case <-r.Context().Done():
			d.note("video given up " + rec)
			return
		}
	}
	if !f.NoETag {
		sum := sha256.Sum256(f.Video)
		w.Header().Set("ETag", `"`+hex.EncodeToString(sum[:8])+`"`)
	}
	w.Header().Set("Content-Type", f.ContentType)
	content := &stallReader{Reader: bytes.NewReader(f.Video), left: stall, ctx: r.Context()}
	http.ServeContent(flushWriter{w}, r, "", mod, content)
}

// stallReader reads its bytes until left of them are read, when left was set, then waits for ctx to end.
type stallReader struct {
	*bytes.Reader
	left int64
	ctx  context.Context
}

func (s *stallReader) Read(p []byte) (int, error) {
	if s.left == 0 {
		return s.Reader.Read(p)
	}
	if s.left < 0 {
		<-s.ctx.Done()
		return 0, s.ctx.Err()
	}
	if int64(len(p)) > s.left {
		p = p[:s.left]
	}
	n, err := s.Reader.Read(p)
	if s.left -= int64(n); s.left == 0 {
		s.left = -1
	}
	return n, err
}

// flushWriter sends each write at once, so the bytes a stalled answer has read reach the phone before it waits.
type flushWriter struct{ http.ResponseWriter }

func (f flushWriter) Write(p []byte) (int, error) {
	n, err := f.ResponseWriter.Write(p)
	if fl, ok := f.ResponseWriter.(http.Flusher); ok {
		fl.Flush()
	}
	return n, err
}

func fail(w http.ResponseWriter, status int, code string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(sync.ErrorBody{Code: code, Message: code})
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(v)
}

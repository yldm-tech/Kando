package sync

import (
	"bytes"
	"errors"
	"net/netip"
	"net/url"
	"regexp"
	"strings"
	"testing"
)

func TestPairURLReadsBackWhatItWrites(t *testing.T) {
	fp := Fingerprint([]byte("certificate"))
	p := PairURL{
		Addrs:       []netip.AddrPort{netip.MustParseAddrPort("192.168.1.20:52817"), netip.MustParseAddrPort("10.0.0.5:52817")},
		Code:        "042917",
		Fingerprint: fp,
		Name:        "Evan's MacBook Pro & co",
	}
	s := p.String()
	if !strings.HasPrefix(s, "kando://pair?a=192.168.1.20:52817,10.0.0.5:52817&c=042917&fp=") || !strings.HasSuffix(s, "&n=Evan's+MacBook+Pro+%26+co") {
		t.Fatalf("pairing URL %q", s)
	}
	got, err := ParsePairURL(s)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Addrs) != 2 || got.Addrs[0] != p.Addrs[0] || got.Addrs[1] != p.Addrs[1] || got.Code != p.Code || !bytes.Equal(got.Fingerprint, fp) || got.Name != p.Name {
		t.Fatalf("read back %+v, want %+v", got, p)
	}
}

// A value of the pairing URL reads back whatever bytes it holds: the characters that end or change a value (& + ; # %), a space, ones a query may not hold and ones that are not ASCII.
func TestPairURLValuesReadBackAnyText(t *testing.T) {
	var all strings.Builder
	for c := 1; c < 256; c++ {
		all.WriteByte(byte(c))
	}
	for _, name := range []string{all.String(), "a&b=c+d;e#f%g h?i/j:k", "Evan 的 MacBook Pro", "100%25"} {
		p := PairURL{Addrs: []netip.AddrPort{netip.MustParseAddrPort("[fe80::1%en0]:52817")}, Code: "123456", Fingerprint: Fingerprint(nil), Name: name}
		got, err := ParsePairURL(p.String())
		if err != nil || got.Name != name || got.Addrs[0] != p.Addrs[0] {
			t.Errorf("name %q read back as %q, addresses %v, %v", name, got.Name, got.Addrs, err)
		}
	}
}

func TestParsePairURLRefusesWhatIsNotOne(t *testing.T) {
	good := PairURL{Addrs: []netip.AddrPort{netip.MustParseAddrPort("192.168.1.20:52817")}, Code: "123456", Fingerprint: Fingerprint(nil), Name: "Mac"}.String()
	for name, s := range map[string]string{
		"another scheme": strings.Replace(good, "kando://", "https://", 1),
		"another host":   strings.Replace(good, "://pair", "://open", 1),
		"no address":     strings.Replace(good, "a=192.168.1.20:52817", "a=", 1),
		"a host name":    strings.Replace(good, "192.168.1.20", "mac.local", 1),
		"no port":        strings.Replace(good, ":52817", "", 1),
		"a short code":   strings.Replace(good, "c=123456", "c=12345", 1),
		"letters":        strings.Replace(good, "c=123456", "c=12345a", 1),
		"a short pin":    PairURL{Addrs: []netip.AddrPort{netip.MustParseAddrPort("192.168.1.20:52817")}, Code: "123456", Fingerprint: []byte{1, 2, 3}}.String(),
	} {
		if _, err := ParsePairURL(s); !errors.Is(err, ErrNotPairURL) {
			t.Errorf("%s: %q read with error %v", name, s, err)
		}
	}
}

func TestShortFingerprintIsFourGroupsOfFour(t *testing.T) {
	got := ShortFingerprint(Fingerprint([]byte("certificate")))
	if !regexp.MustCompile(`^[A-Z2-7]{4} [A-Z2-7]{4} [A-Z2-7]{4} [A-Z2-7]{4}$`).MatchString(got) {
		t.Fatalf("short form %q", got)
	}
	if other := ShortFingerprint(Fingerprint([]byte("another"))); other == got {
		t.Fatalf("two certificates share the short form %q", got)
	}
	if ShortFingerprint([]byte{1, 2}) != "" {
		t.Fatal("a fingerprint too short has a short form")
	}
}

// The desktop's host name is an addition to the pairing URL: a URL with it reads back with it, one without it reads as before, a host name that is not a local one is left out rather than refused, and a phone of before it, which reads only the parameters it knows, still reads the rest.
func TestPairURLHostIsAnAddition(t *testing.T) {
	p := PairURL{Addrs: []netip.AddrPort{netip.MustParseAddrPort("192.168.88.199:64315")}, Code: "123456", Fingerprint: Fingerprint(nil), Name: "Mac", Host: "Evans-MacBook-Pro.local"}
	s := p.String()
	if !strings.Contains(s, "&n=Mac&h=Evans-MacBook-Pro.local") {
		t.Fatalf("pairing URL %q", s)
	}
	got, err := ParsePairURL(s)
	if err != nil || got.Host != p.Host || got.Addrs[0] != p.Addrs[0] {
		t.Fatalf("read back %+v, %v", got, err)
	}
	p.Host = ""
	if s := p.String(); strings.Contains(s, "h=") {
		t.Fatalf("pairing URL without a host name %q", s)
	}
	if got, err := ParsePairURL(p.String()); err != nil || got.Host != "" {
		t.Fatalf("a URL of before it read %+v, %v", got, err)
	}
	for _, h := range []string{"example.com", "evil.example.com", "a..local", "-x.local", "x y.local", "local"} {
		got, err := ParsePairURL(strings.Replace(s, "&n=Mac", "&n=Mac&h="+url.QueryEscape(h), 1))
		if err != nil || got.Host != "" {
			t.Errorf("host %q read %+v, %v", h, got, err)
		}
	}
	// What a phone of before it reads: the query's a, c, fp and n, whatever else the URL holds.
	u, _ := url.Parse(PairURL{Addrs: p.Addrs, Code: p.Code, Fingerprint: p.Fingerprint, Name: "Mac", Host: "Mac.local"}.String())
	if q := u.Query(); q.Get("a") != "192.168.88.199:64315" || q.Get("c") != "123456" || q.Get("n") != "Mac" || q.Get("fp") == "" {
		t.Fatalf("query %v", q)
	}
}

func TestValidLocalHost(t *testing.T) {
	for h, want := range map[string]bool{
		"Evans-MacBook-Pro.local": true, "mac.LOCAL": true, "a.b.local": true,
		"": false, "local": false, ".local": false, "mac.local.": false, "mac.lan": false, "mac_1.local": false, "-mac.local": false, "mac-.local": false, strings.Repeat("a", 64) + ".local": false,
	} {
		if ValidLocalHost(h) != want {
			t.Errorf("ValidLocalHost(%q) = %v", h, !want)
		}
	}
}

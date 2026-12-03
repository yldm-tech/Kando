package sync

import (
	"crypto/sha256"
	"encoding/base32"
	"encoding/base64"
	"errors"
	"fmt"
	"net/netip"
	"net/url"
	"strings"
)

// Fingerprint is the SHA-256 of a certificate's DER bytes, by which a phone pins the desktop's.
func Fingerprint(der []byte) []byte {
	sum := sha256.Sum256(der)
	return sum[:]
}

// ShortFingerprint is the form of fingerprint a person compares by eye, as the desktop shows it beside the code and a phone paired by hand shows it before it trusts the desktop: its first 80 bits in base32, four groups of four, as "MZXW 6YTB OJUW U3DP". "" for a fingerprint shorter than that.
func ShortFingerprint(fingerprint []byte) string {
	if len(fingerprint) < 10 {
		return ""
	}
	s := base32.StdEncoding.EncodeToString(fingerprint[:10])
	return s[0:4] + " " + s[4:8] + " " + s[8:12] + " " + s[12:16]
}

// PairURL is what the desktop's pairing QR code holds: kando://pair?a=<ip:port>[,<ip:port>…]&c=<code>&fp=<fingerprint, base64url>&n=<desktop name>[&h=<host name>][&r=<box link>&k=<key, base64url>], h the desktop's name on the local network when it has one, r and k the pairing mailbox of the relay (relay_pair.go) while the desktop's relay is on. A phone of before them skips h, r and k, and a phone reads a URL without them as before.
type PairURL struct {
	// Addrs are where the desktop listens, each an IP address and a port.
	Addrs []netip.AddrPort
	// Code is the one-time pairing code.
	Code string
	// Fingerprint is the SHA-256 of the desktop's certificate (Fingerprint).
	Fingerprint []byte
	// Name is the desktop's name.
	Name string
	// Host is the desktop's name on the local network, an mDNS name such as "Evans-MacBook-Pro.local" (ValidLocalHost), at which a phone looks for it at the port of Addrs once the network gave it another address; "" for a desktop that has none.
	Host string
	// Relay is the pairing mailbox through the desktop's relay, nil while its relay is off.
	Relay *PairRelay
}

// The pairing URL's scheme and host.
const (
	PairScheme = "kando"
	PairHost   = "pair"
)

// String is the URL, its query in the order of the protocol: a, c, fp, n, h, r, k. Each value is escaped by queryValue, which leaves the characters a query may hold as they are, so the QR code of a URL carrying a relay's link stays small.
func (p PairURL) String() string {
	addrs := make([]string, len(p.Addrs))
	for i, a := range p.Addrs {
		addrs[i] = a.String()
	}
	query := "a=" + queryValue(strings.Join(addrs, ",")) +
		"&c=" + queryValue(p.Code) +
		"&fp=" + base64.RawURLEncoding.EncodeToString(p.Fingerprint) +
		"&n=" + queryValue(p.Name)
	if p.Host != "" {
		query += "&h=" + queryValue(p.Host)
	}
	if p.Relay != nil {
		query += "&r=" + queryValue(p.Relay.Box) + "&k=" + base64.RawURLEncoding.EncodeToString(p.Relay.Key)
	}
	return PairScheme + "://" + PairHost + "?" + query
}

// queryValue escapes s as a value of the pairing URL's query, which url.ParseQuery reads back to s: a space becomes "+", and every byte but the letters, digits and the characters RFC 3986 lets a query hold that do not end or change a value there becomes %XX. url.QueryEscape escapes those as well (: / = ? and the like), which takes a relay's presigned link, full of them, to three times their length in the QR code; ParsePairURL, as every phone already has it, reads a value either way.
func queryValue(s string) string {
	const hex = "0123456789ABCDEF"
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		switch c := s[i]; {
		case c == ' ':
			b.WriteByte('+')
		case 'a' <= c && c <= 'z', 'A' <= c && c <= 'Z', '0' <= c && c <= '9', strings.IndexByte("-._~!$'()*,:@/?=", c) >= 0:
			b.WriteByte(c)
		default:
			b.WriteByte('%')
			b.WriteByte(hex[c>>4])
			b.WriteByte(hex[c&15])
		}
	}
	return b.String()
}

// ErrNotPairURL is ParsePairURL's error for text that is not a kando://pair URL.
var ErrNotPairURL = errors.New("not a Kando pairing URL")

// ParsePairURL reads a pairing URL as String writes it. Every address must be an IP address with a port, the code CodeDigits digits and the fingerprint a SHA-256 in base64url; the name may be empty. A host name that is not a local one (ValidLocalHost) is left out rather than refused, so a phone still pairs with the addresses. A mailbox (r and k) needs both: an http or https link and a key of RelayKeySize bytes in base64url.
func ParsePairURL(s string) (PairURL, error) {
	u, err := url.Parse(strings.TrimSpace(s))
	if err != nil || u.Scheme != PairScheme || u.Host != PairHost {
		return PairURL{}, ErrNotPairURL
	}
	q := u.Query()
	var p PairURL
	for part := range strings.SplitSeq(q.Get("a"), ",") {
		addr, err := netip.ParseAddrPort(strings.TrimSpace(part))
		if err != nil {
			return PairURL{}, fmt.Errorf("%w: address %q: %v", ErrNotPairURL, part, err)
		}
		p.Addrs = append(p.Addrs, addr)
	}
	p.Code = q.Get("c")
	if !ValidCode(p.Code) {
		return PairURL{}, fmt.Errorf("%w: code %q", ErrNotPairURL, p.Code)
	}
	p.Fingerprint, err = base64.RawURLEncoding.DecodeString(q.Get("fp"))
	if err != nil || len(p.Fingerprint) != sha256.Size {
		return PairURL{}, fmt.Errorf("%w: fingerprint %q", ErrNotPairURL, q.Get("fp"))
	}
	p.Name = q.Get("n")
	if h := q.Get("h"); ValidLocalHost(h) {
		p.Host = h
	}
	if q.Has("r") || q.Has("k") {
		box, err := url.Parse(q.Get("r"))
		if err != nil || (box.Scheme != "https" && box.Scheme != "http") || box.Host == "" {
			return PairURL{}, fmt.Errorf("%w: mailbox link %q", ErrNotPairURL, q.Get("r"))
		}
		key, err := base64.RawURLEncoding.DecodeString(q.Get("k"))
		if err != nil || len(key) != RelayKeySize {
			return PairURL{}, fmt.Errorf("%w: mailbox key", ErrNotPairURL)
		}
		p.Relay = &PairRelay{Box: q.Get("r"), Key: key}
	}
	return p, nil
}

// ValidCode reports whether code has the form of a pairing code: CodeDigits digits.
func ValidCode(code string) bool {
	if len(code) != CodeDigits {
		return false
	}
	for _, r := range code {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// ValidLocalHost reports whether name is a host name on the local network, as a desktop names itself to its phones (PairURL.Host, Hello.Host): DNS labels of letters, digits and hyphens under ".local", which the phone's system resolves by multicast DNS. A phone looks for its desktop at no other name, so a pairing URL or a desktop cannot point it at a host on the internet.
func ValidLocalHost(name string) bool {
	if len(name) > 253 || !strings.HasSuffix(strings.ToLower(name), ".local") {
		return false
	}
	labels := strings.Split(name, ".")
	if len(labels) < 2 {
		return false
	}
	for _, label := range labels {
		if label == "" || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, r := range label {
			if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-') {
				return false
			}
		}
	}
	return true
}

package phonesync

import (
	"math"

	"rsc.io/qr"
)

// QRSide is the side, in points, of the place the settings page gives the pairing QR code, the white around it included: the same whatever the URL, though a URL carrying the relay's link is nearly five times a plain one, so the page does not change shape with it.
const QRSide = 192

// QRMinPoints is the fewest points a module of the code takes on screen, which a phone's camera still reads from across a desk; a code too dense for QRSide at that grows past it rather than shrink further.
const QRMinPoints = 2

// QRPoints is how many points each module of a code modules across (its white included, as QRCode counts it) takes on screen: the most half points that fit QRSide, so on a 2x screen every module is whole pixels, but not fewer than QRMinPoints.
func QRPoints(modules int) float64 {
	if modules <= 0 {
		return QRMinPoints
	}
	return max(math.Floor(2*QRSide/float64(modules))/2, QRMinPoints)
}

// QRCode is text as a QR code, a PNG of black modules on white with the four modules of white the code needs around it, and how many modules it is across, that white included. Each module takes twice QRPoints pixels, the pixels of a 2x screen at the size the page shows it. It uses error correction level L, which recovers 7% of the code against M's 15%: the code is read off a screen, flat, lit from within and clean, not off paper that tears or smudges, and L takes a URL with the relay's link from 97 modules across to 85, so each module is bigger at the same size.
func QRCode(text string) (png []byte, modules int, err error) {
	code, err := qr.Encode(text, qr.L)
	if err != nil {
		return nil, 0, err
	}
	modules = code.Size + 8
	code.Scale = int(2 * QRPoints(modules))
	return code.PNG(), modules, nil
}

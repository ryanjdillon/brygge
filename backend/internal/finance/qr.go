package finance

import (
	"fmt"
	"strings"

	"github.com/boombuler/barcode/qr"
)

// qrQuietZone is the blank border round the code, in modules. ISO/IEC 18004
// asks for four.
const qrQuietZone = 4

// qrSVG draws a QR code for url as an SVG, one square per dark module. Typst
// has no QR support of its own, and a Typst package would be fetched from the
// network, so Go draws it with github.com/boombuler/barcode, which the TOTP
// enrolment (pquerna/otp) and the harbor QR posters already use. Error
// correction is M (15%), as for the posters.
func qrSVG(url string) ([]byte, error) {
	code, err := qr.Encode(url, qr.M, qr.Auto)
	if err != nil {
		return nil, fmt.Errorf("faktura PDF: QR code: %w", err)
	}
	b := code.Bounds()
	n := b.Dx()
	size := n + 2*qrQuietZone
	var path strings.Builder
	for y := 0; y < n; y++ {
		for x := 0; x < n; x++ {
			if r, _, _, _ := code.At(b.Min.X+x, b.Min.Y+y).RGBA(); r < 0x8000 {
				fmt.Fprintf(&path, "M%d %dh1v1h-1z", x+qrQuietZone, y+qrQuietZone)
			}
		}
	}
	return []byte(fmt.Sprintf(
		`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 %[1]d %[1]d" shape-rendering="crispEdges">`+
			`<rect width="%[1]d" height="%[1]d" fill="#fff"/><path fill="#000" d="%[2]s"/></svg>`,
		size, path.String())), nil
}

package billpdf

import (
	"bytes"
	"errors"
	"image"
	"image/draw"
	_ "image/jpeg" // a logo may be a JPEG
	"image/png"
)

const (
	logoBytes          = 200 << 10
	logoWide, logoTall = 1600, 800 // pixels
)

var ErrLogo = errors.New("the logo must be a PNG or JPEG picture of at most 200 KB and 1600 by 800 pixels")

// CleanLogo checks a logo and writes it again as a plain PNG the bill can carry,
// without whatever else the file held.
func CleanLogo(data []byte) ([]byte, error) {
	if len(data) > logoBytes {
		return nil, ErrLogo
	}
	c, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || c.Width < 1 || c.Height < 1 || c.Width > logoWide || c.Height > logoTall {
		return nil, ErrLogo
	}
	from, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, ErrLogo
	}
	plain := image.NewNRGBA(image.Rect(0, 0, c.Width, c.Height))
	draw.Draw(plain, plain.Bounds(), from, from.Bounds().Min, draw.Src)
	var out bytes.Buffer
	if err := png.Encode(&out, plain); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

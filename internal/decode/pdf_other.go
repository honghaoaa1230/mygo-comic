//go:build !darwin

package decode

import (
	"errors"

	"github.com/egoist/mygo/ui"
)

// PDFDocument is a stub on non-darwin platforms.
type PDFDocument struct{}

// OpenPDF returns errors.ErrUnsupported on non-darwin platforms.
func OpenPDF(_ []byte) (*PDFDocument, error) {
	return nil, errors.ErrUnsupported
}

// PageCount returns 0 on non-darwin platforms.
func (d *PDFDocument) PageCount() int {
	return 0
}

// RenderPage returns errors.ErrUnsupported on non-darwin platforms.
func (d *PDFDocument) RenderPage(_ int, _ int) (*ui.Bitmap, error) {
	return nil, errors.ErrUnsupported
}

// Close returns nil on non-darwin platforms.
func (d *PDFDocument) Close() error {
	return nil
}

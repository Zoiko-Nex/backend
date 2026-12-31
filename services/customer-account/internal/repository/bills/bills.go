// Package bills reads issued bills and credit notes from billing-invoice, as this service's own
// platform account.
package bills

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/url"

	"github.com/zoiko/zoikonex/packages/platform/serviceclient"

	"zoikonex/customer-account/internal/domain/message"
)

// maxPDF is well over any bill; mail servers refuse larger messages.
const maxPDF = 10 << 20

type Client struct{ Service *serviceclient.Client }

func (c Client) PDF(ctx context.Context, tenantID, billID string) ([]byte, error) {
	return c.read(ctx, tenantID, "/v1/issued-bills/"+url.PathEscape(billID)+"/pdf")
}

func (c Client) CreditNotePDF(ctx context.Context, tenantID, billID, noteID string) ([]byte, error) {
	return c.read(ctx, tenantID, "/v1/issued-bills/"+url.PathEscape(billID)+"/credit-notes/"+url.PathEscape(noteID)+"/pdf")
}

func (c Client) read(ctx context.Context, tenantID, path string) ([]byte, error) {
	f := serviceclient.File{Max: maxPDF}
	err := c.Service.Do(ctx, http.MethodGet, tenantID, path, nil, &f)
	var se *serviceclient.StatusError
	switch {
	// The code tells a bill that is not there from a route that is not there.
	case errors.As(err, &se) && se.Status == http.StatusNotFound && se.Code == "NOT_FOUND":
		return nil, message.ErrNotFound
	case err != nil:
		return nil, err
	case !bytes.HasPrefix(f.Body, []byte("%PDF-")):
		return nil, errors.New("billing did not answer with a PDF")
	}
	return f.Body, nil
}

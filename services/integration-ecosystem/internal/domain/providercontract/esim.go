package providercontract

import "strings"

// ESIMCodeRequest asks for the code a phone scans to install one eSIM.
type ESIMCodeRequest struct {
	ICCID string `json:"iccid"`
}

func (r *ESIMCodeRequest) Validate() error {
	if strings.TrimSpace(r.ICCID) == "" {
		return NewError(ErrCodeInvalidRequest, "iccid is required", "", "")
	}
	return nil
}

// ESIMCode is that code as a picture. Whoever holds it can put the line on
// their own phone, so it is never logged or stored.
type ESIMCode struct {
	MediaType string `json:"media_type"`
	Image     []byte `json:"image_base64"`
}

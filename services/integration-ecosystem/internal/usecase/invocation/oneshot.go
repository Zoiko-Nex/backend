package invocation

import (
	"errors"
	"fmt"
	"net/http"
)

// A write sent with no body cannot be protected from Go's automatic resend by
// clearing GetBody: with nothing to rewind, the client resends it whenever a
// reused keep-alive connection fails before the answer and the request looks
// idempotent (an Idempotency-Key header is enough). The client only does that
// on a reused connection, so such writes go through a client whose transport
// never keeps a connection alive. It is a clone of the configured transport,
// so the egress guard's dialer, TLS settings, proxy and timeouts all carry
// over; the shared transport itself is never changed.

var (
	// ErrWriteRedirectRefused: a write's answer was a redirect. It is never
	// followed: a 307 or 308 would submit the write again, to another URL, and
	// no provider has approved that.
	ErrWriteRedirectRefused = errors.New("the provider answered a write with a redirect, which is never followed")

	// errNoOneShotTransport: the configured client's transport is not one
	// this package can clone, so no connection-per-write client exists.
	errNoOneShotTransport = errors.New("the outbound client's transport cannot be cloned without keep-alives")
)

// oneShotClient returns a client like base whose connections are used once
// and whose redirects are never followed. base is not changed.
func oneShotClient(base *http.Client) (*http.Client, error) {
	var shared *http.Transport
	switch rt := base.Transport.(type) {
	case *http.Transport:
		shared = rt
	case nil:
		// base sends through http.DefaultTransport; clone that, as it is
		// what base would have used.
		dt, ok := http.DefaultTransport.(*http.Transport)
		if !ok {
			return nil, errNoOneShotTransport
		}
		shared = dt
	default:
		// A wrapper may hold an *http.Transport this package cannot see and
		// would still resend: refuse rather than guess.
		return nil, fmt.Errorf("%w (%T)", errNoOneShotTransport, rt)
	}
	transport := shared.Clone()
	transport.DisableKeepAlives = true

	client := *base
	client.Transport = transport
	baseCheck := base.CheckRedirect
	client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		// The configured policy speaks first, so its refusal (the egress
		// guard's) is the one reported; a policy that would follow is
		// overruled for writes.
		if baseCheck != nil {
			if err := baseCheck(req, via); err != nil {
				return err
			}
		}
		return ErrWriteRedirectRefused
	}
	return &client, nil
}

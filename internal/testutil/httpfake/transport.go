// Package httpfake routes HTTP client requests directly to an in-memory
// handler without opening a host listener.
package httpfake

import (
	"net/http"
	"net/http/httptest"
)

type handlerTransport struct {
	handler http.Handler
}

func (t handlerTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	serverReq := req.Clone(req.Context())
	serverReq.RequestURI = req.URL.RequestURI()
	recorder := httptest.NewRecorder()
	t.handler.ServeHTTP(recorder, serverReq)
	resp := recorder.Result()
	resp.Request = req
	return resp, nil
}

// Client returns an HTTP client whose requests are served by handler in memory.
func Client(handler http.Handler) *http.Client {
	return &http.Client{Transport: handlerTransport{handler: handler}}
}

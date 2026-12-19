// Package runtimeguard keeps the bindings of the application for its own
// page. Plugin code runs in sandboxed frames of the same window; without this
// guard, such a frame could call a bound method by loading or navigating to
// the runtime address of Wails.
package runtimeguard

import (
	"log/slog"
	"net/http"
)

// runtimePath is where the Wails runtime receives the calls of the page.
const runtimePath = "/wails/runtime"

// clientHeader is a header the Wails runtime sends with every call. A frame
// of another origin cannot send it without a preflight the runtime refuses,
// and a navigation or an image never carries it.
const clientHeader = "x-wails-client-id"

// opaqueOrigin is the origin a sandboxed frame sends.
const opaqueOrigin = "null"

// Middleware refuses the runtime calls that do not come from the page of the
// application: anything but a POST carrying the runtime header, and anything
// sent from a sandboxed frame.
func Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.Path == runtimePath && !allowed(request) {
			slog.Warn("refused a runtime call from outside the page",
				"method", request.Method, "origin", request.Header.Get("Origin"))
			http.Error(writer, http.StatusText(http.StatusForbidden), http.StatusForbidden)
			return
		}
		next.ServeHTTP(writer, request)
	})
}

func allowed(request *http.Request) bool {
	return request.Method == http.MethodPost &&
		request.Header.Get(clientHeader) != "" &&
		request.Header.Get("Origin") != opaqueOrigin
}

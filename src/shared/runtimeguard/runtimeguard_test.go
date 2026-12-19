package runtimeguard

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestMiddlewareKeepsTheRuntimeForThePage(t *testing.T) {
	cases := []struct {
		name    string
		method  string
		path    string
		headers map[string]string
		want    int
	}{
		{"call of the page", http.MethodPost, runtimePath, map[string]string{clientHeader: "client"}, http.StatusOK},
		{"navigation", http.MethodGet, runtimePath + "?object=1&method=2", nil, http.StatusForbidden},
		{"post without the runtime header", http.MethodPost, runtimePath, nil, http.StatusForbidden},
		{"preflight", http.MethodOptions, runtimePath, map[string]string{clientHeader: "client"}, http.StatusForbidden},
		{"sandboxed frame", http.MethodPost, runtimePath, map[string]string{clientHeader: "client", "Origin": "null"}, http.StatusForbidden},
		{"other address", http.MethodGet, "/index.html", nil, http.StatusOK},
	}
	handler := Middleware(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		writer.WriteHeader(http.StatusOK)
	}))
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			request := httptest.NewRequest(testCase.method, testCase.path, nil)
			for name, value := range testCase.headers {
				request.Header.Set(name, value)
			}
			recorder := httptest.NewRecorder()
			handler.ServeHTTP(recorder, request)
			if recorder.Code != testCase.want {
				t.Fatalf("status = %d, want %d", recorder.Code, testCase.want)
			}
		})
	}
}

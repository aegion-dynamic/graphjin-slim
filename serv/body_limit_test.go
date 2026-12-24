package serv

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestRequestBodyLimit(t *testing.T) {
	conf, err := NewConfig("app_name: test\n", "yaml")
	if err != nil {
		t.Fatal(err)
	}
	s, err := NewGraphJinService(conf)
	if err != nil {
		t.Fatal(err)
	}

	// The service has no database, so a body that is read in full gets 503.
	for name, h := range map[string]http.Handler{
		"/api/v1/rest/SaveBio": s.REST(nil),
		"/api/v1/graphql":      s.GraphQL(nil),
	} {
		for size, want := range map[int]int{
			200_000:      http.StatusServiceUnavailable,
			maxReadBytes: http.StatusRequestEntityTooLarge,
		} {
			body := `{"variables":{"bio":"` + strings.Repeat("a", size) + `"}}`
			w := httptest.NewRecorder()
			h.ServeHTTP(w, httptest.NewRequest(http.MethodPost, name, strings.NewReader(body)))
			if w.Code != want {
				t.Errorf("%s with %d bytes: got %d %s, want %d", name, len(body), w.Code, w.Body, want)
			}
		}
	}
}
